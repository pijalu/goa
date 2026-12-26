#!/usr/bin/env bash
# Deterministic WebUI orchestration-template e2e (spec §12.2).
#
# Uses an owned `goa server` (default blocks plane) on an isolated port with an
# isolated GOA_HOME and project directory, plus e2e/mockllm/server.py and a
# headless Chromium driven ONLY through `agent-browser` page keys.
#
# Proves:
#   - Actual /orchestrate picker renders sorted entries, default marker,
#     Legacy roles / active model, and `+ New template` (screenshot 01).
#   - Picker `+ New template` -> Cancel, and Escape on picker, write zero bytes
#     to home/project config, start zero runs, and issue zero LLM requests.
#   - Shared wizard creates `web-new` (invalid ID rejected first), adds
#     orchestrator (mock-orch / xhigh) and worker (mock-work / medium) roles,
#     persists per-role thinking (verified in Role worker: -> Thinking level),
#     saves and returns to the picker with `web-new` preselected.
#   - Selecting `web-new` prompts Objective; empty objective is rejected with
#     zero runs; second selection + objective completes a mock orchestration.
#   - DOM blocks + virtual terminal (#rows) render orchestrator/worker/synthesis;
#     active session model stays mock-chat; screenshots of picker, role editor,
#     configured hub, picker-after-create, and completed run are captured.
#   - Literal `/orchestrate :template:review` in WebUI also runs to completion.
#   - events.jsonl and exact artifact bytes verified by e2e/verify_run.py.
#
# Env overrides:
#   E2E_ROOT     evidence dir (default: mktemp under TMPDIR)
#   GOA_BIN      reuse an existing goa binary instead of building one
#   AGENT_BROWSER_BIN  path to agent-browser CLI (default: agent-browser in PATH)
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd -P)"
cd "$REPO_ROOT"

E2E_ROOT="${E2E_ROOT:-$(mktemp -d "${TMPDIR:-/tmp}/goa-tpl-webui-e2e.XXXXXX")}"
mkdir -p "$E2E_ROOT"
E2E_ROOT="$(cd "$E2E_ROOT" && pwd -P)"
export E2E_ROOT
RESULTS_TSV="$E2E_ROOT/results.tsv"
if [ ! -f "$RESULTS_TSV" ]; then
  printf 'scenario\tassertion\tstatus\tdetail\n' > "$RESULTS_TSV"
fi

AGENT_BROWSER_BIN="${AGENT_BROWSER_BIN:-agent-browser}"
if ! command -v "$AGENT_BROWSER_BIN" >/dev/null 2>&1; then
  if [ -x /opt/homebrew/bin/agent-browser ]; then
    AGENT_BROWSER_BIN=/opt/homebrew/bin/agent-browser
  else
    echo "FAIL: agent-browser not found" >&2
    exit 1
  fi
fi
export AGENT_BROWSER_BIN

BUILD_DIR="$(mktemp -d "${TMPDIR:-/tmp}/goa-tpl-webui-build.XXXXXX")"
GOA_BIN_RESOLVED="${GOA_BIN:-$BUILD_DIR/goa}"
CDP_PREP="$BUILD_DIR/cdp_prep"
if [ -z "${GOA_BIN:-}" ]; then
  (cd "$REPO_ROOT" && go build -o "$GOA_BIN_RESOLVED" ./cmd/goa)
fi
(cd "$REPO_ROOT" && go build -o "$CDP_PREP" ./e2e/cdp_prep)
export CDP_PREP_BIN="$CDP_PREP"
export GOA_BIN_PATH="$GOA_BIN_RESOLVED"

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
export MOCK_PORT WEB_PORT

HOME_DIR="$E2E_ROOT/home"
PROJ_DIR="$E2E_ROOT/proj"
OS_HOME_DIR="$E2E_ROOT/os_home"
export HOME_DIR PROJ_DIR
mkdir -p "$HOME_DIR/.goa" "$PROJ_DIR/.goa" "$OS_HOME_DIR" "$E2E_ROOT/events"

python3 - "$HOME_DIR" "$PROJ_DIR" "$MOCK_PORT" "$E2E_ROOT" <<'PY'
import json, sys

home_dir, proj_dir, port, root = sys.argv[1], sys.argv[2], int(sys.argv[3]), sys.argv[4]

def role(model, think):
    return {"model": model, "provider": "mock", "thinking_level": think}

home_cfg = {
    "active_provider": "mock",
    "active_model": "mock-chat",
    "providers": [{"id": "mock", "name": "Mock", "endpoint": f"http://127.0.0.1:{port}/v1", "api_key": "mock-key", "preferred": True}],
    "models": [
        {"id": "mock-chat", "provider": "mock", "model": "mock-chat", "thinking_level": "off"},
        {"id": "mock-orch", "provider": "mock", "model": "mock-orch", "thinking_level": "high"},
        {"id": "mock-work", "provider": "mock", "model": "mock-work", "thinking_level": "low"},
    ],
    "orchestrator": {
        "default_template": "alpha-pre",
        "defaults": {"topology": "hub", "run_timeout": "5m", "activity_timeout": "2m"},
        "templates": {
            "alpha-pre": {"topology": "hub", "roles": {"orchestrator": role("mock-orch", "high"), "worker": role("mock-work", "low")}},
            "review": {"topology": "hub", "roles": {"orchestrator": role("mock-orch", "xhigh"), "worker": role("mock-work", "medium")}},
        },
    },
}
with open(f"{home_dir}/.goa/config.yaml", "w") as f:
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
with open(f"{proj_dir}/.goa/config.yaml", "w") as f:
    json.dump(proj_cfg, f, indent=2)

script = {"rules": [
    {"model": "mock-orch", "match": "Specialist outputs:", "reply": "ORCHESTRATOR_SYNTHESIS_OK worker verified"},
    {"model": "mock-orch", "tool": {"id": "call_orch_delegate_1", "name": "delegate",
      "args": {"role": "worker", "task": "Write worker-artifact.txt with exact content MOCK_WORKER_ARTIFACT_OK followed by newline"}},
     "after_tool": "ORCHESTRATOR_INNER_DONE"},
    {"model": "mock-work", "tool": {"id": "call_worker_write_1", "name": "write",
      "args": {"path": "worker-artifact.txt", "content": "MOCK_WORKER_ARTIFACT_OK\n"}},
     "after_tool": "WORKER_DONE wrote worker-artifact.txt"},
]}
json.dump(script, open(f"{root}/mock_script.json", "w"))
PY

MOCK_LOG="$E2E_ROOT/mock_requests.log"
: > "$MOCK_LOG"
MOCK_LLM_PORT="$MOCK_PORT" MOCK_MODEL_ID="mock-chat" MOCK_SCRIPT="$E2E_ROOT/mock_script.json" \
  MOCK_LLM_LOG="$MOCK_LOG" python3 "$REPO_ROOT/e2e/mockllm/server.py" \
  > "$E2E_ROOT/mock_server.out" 2>&1 &
MOCK_PID=$!
export MOCK_PID MOCK_LOG

SESSION="goa-webui-tpl-$$"
export AGENT_BROWSER_SESSION="$SESSION"
WEB_PID=""

cleanup() {
  local rc=$?
  trap - EXIT
  local cleanup_failed=0
  local report="$E2E_ROOT/cleanup.txt"
  : > "$report"

  # 1. Identify our owned Chrome root PID via its CDP listening port and its profile dir.
  local chrome_pid="" udd="" ws_out="" cdp_port=""
  if command -v lsof >/dev/null 2>&1; then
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
  fi
  if [ -n "$chrome_pid" ]; then
    udd="$(ps -p "$chrome_pid" -o args= 2>/dev/null | python3 -c 'import re,sys; m=re.search(r"--user-data-dir=(\S+)", sys.stdin.read()); print(m.group(1) if m else "")' || true)"
    local root_args
    root_args="$(ps -p "$chrome_pid" -o args= 2>/dev/null || true)"
    if printf '%s' "$root_args" | grep -q -- "--headless"; then
      echo "chrome_headless pid=$chrome_pid udd=$udd" >> "$report"
      printf 'cleanup\tchrome_headless\tPASS\tpid=%s udd=%s\n' "$chrome_pid" "$udd" >> "$RESULTS_TSV"
    else
      echo "chrome_headless MISSING on pid=$chrome_pid" >> "$report"
      printf 'cleanup\tchrome_headless\tFAIL\tpid=%s\n' "$chrome_pid" >> "$RESULTS_TSV"
      cleanup_failed=1
    fi
  fi

  # 2. Close ONLY our named agent-browser session.
  AGENT_BROWSER_SESSION="$SESSION" "$AGENT_BROWSER_BIN" close > /dev/null 2>&1 || true
  sleep 1.5

  if [ -n "$chrome_pid" ]; then
    if ps -p "$chrome_pid" >/dev/null 2>&1; then
      local still_args
      still_args="$(ps -p "$chrome_pid" -o args= 2>/dev/null || true)"
      if [ -n "$udd" ] && printf '%s' "$still_args" | grep -qF "$udd"; then
        kill -9 "$chrome_pid" 2>/dev/null || true
        sleep 0.5
      fi
    fi
    if ps -p "$chrome_pid" >/dev/null 2>&1; then
      echo "chrome_root_pid $chrome_pid STILL_ALIVE" >> "$report"
      printf 'cleanup\tchrome_root_stopped\tFAIL\tpid=%s\n' "$chrome_pid" >> "$RESULTS_TSV"
      cleanup_failed=1
    else
      echo "chrome_root_pid $chrome_pid stopped" >> "$report"
      printf 'cleanup\tchrome_root_stopped\tPASS\tpid=%s\n' "$chrome_pid" >> "$RESULTS_TSV"
    fi
  fi

  local bchk_rc=0
  python3 - "$SESSION" "$udd" <<'PY' > "$E2E_ROOT/browser_cleanup_check.txt" 2>&1 || bchk_rc=$?
import subprocess, sys
session, udd = sys.argv[1], sys.argv[2]
out = subprocess.check_output(["agent-browser", "session", "list"], stderr=subprocess.STDOUT).decode("utf-8", "replace")
sess_ok = session not in out
ps = subprocess.check_output(["ps", "-eo", "pid,args"], stderr=subprocess.DEVNULL).decode("utf-8", "replace")
procs = []
for line in ps.splitlines():
    line = line.strip()
    if not line or "Google Chrome" not in line:
        continue
    pid_s, args = line.split(None, 1)
    if int(pid_s) == __import__("os").getpid():
        continue
    if udd and ("--user-data-dir=" + udd) in args:
        procs.append(pid_s)
print("session_list_ok=" + str(sess_ok), "remaining_chrome_for_udd=" + str(procs))
sys.exit(0 if (sess_ok and not procs) else 1)
PY
  if [ "$bchk_rc" -eq 0 ]; then
    cat "$E2E_ROOT/browser_cleanup_check.txt" >> "$report"
    printf 'cleanup\tbrowser_session_and_profile_gone\tPASS\tsession=%s\n' "$SESSION" >> "$RESULTS_TSV"
  else
    cat "$E2E_ROOT/browser_cleanup_check.txt" >> "$report"
    printf 'cleanup\tbrowser_session_and_profile_gone\tFAIL\tsession=%s\n' "$SESSION" >> "$RESULTS_TSV"
    cleanup_failed=1
  fi

  # 3. Stop owned `goa server` PID (ignores SIGINT/SIGTERM -> escalate to SIGKILL).
  if [ -n "$WEB_PID" ]; then
    kill "$WEB_PID" 2>/dev/null || true
    sleep 0.4
    if kill -0 "$WEB_PID" 2>/dev/null; then
      kill -9 "$WEB_PID" 2>/dev/null || true
    fi
    wait "$WEB_PID" 2>/dev/null || true
    if ps -p "$WEB_PID" >/dev/null 2>&1; then
      echo "web_pid $WEB_PID STILL_ALIVE" >> "$report"
      printf 'cleanup\tserver_pid_stopped\tFAIL\tpid=%s\n' "$WEB_PID" >> "$RESULTS_TSV"
      cleanup_failed=1
    else
      echo "web_pid $WEB_PID stopped" >> "$report"
      printf 'cleanup\tserver_pid_stopped\tPASS\tpid=%s\n' "$WEB_PID" >> "$RESULTS_TSV"
    fi
  fi
  if [ "$(port_free "$WEB_PORT")" = "yes" ]; then
    echo "web_port $WEB_PORT free" >> "$report"
    printf 'cleanup\tserver_port_free\tPASS\tport=%s\n' "$WEB_PORT" >> "$RESULTS_TSV"
  else
    echo "web_port $WEB_PORT STILL_BOUND" >> "$report"
    printf 'cleanup\tserver_port_free\tFAIL\tport=%s\n' "$WEB_PORT" >> "$RESULTS_TSV"
    cleanup_failed=1
  fi

  # 4. Stop owned mock server and verify its port free.
  if [ -n "$MOCK_PID" ] && kill -0 "$MOCK_PID" 2>/dev/null; then
    kill "$MOCK_PID" 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      kill -0 "$MOCK_PID" 2>/dev/null || break
      sleep 0.1
    done
    kill -9 "$MOCK_PID" 2>/dev/null || true
  fi
  [ -n "$MOCK_PID" ] && wait "$MOCK_PID" 2>/dev/null || true
  if [ -n "$MOCK_PID" ] && ps -p "$MOCK_PID" >/dev/null 2>&1; then
    echo "mock_pid $MOCK_PID STILL_ALIVE" >> "$report"
    printf 'cleanup\tmock_pid_stopped\tFAIL\tpid=%s\n' "$MOCK_PID" >> "$RESULTS_TSV"
    cleanup_failed=1
  else
    echo "mock_pid $MOCK_PID stopped" >> "$report"
    printf 'cleanup\tmock_pid_stopped\tPASS\tpid=%s\n' "$MOCK_PID" >> "$RESULTS_TSV"
  fi
  if [ "$(port_free "$MOCK_PORT")" = "yes" ]; then
    echo "mock_port $MOCK_PORT free" >> "$report"
    printf 'cleanup\tmock_port_free\tPASS\tport=%s\n' "$MOCK_PORT" >> "$RESULTS_TSV"
  else
    echo "mock_port $MOCK_PORT STILL_BOUND" >> "$report"
    printf 'cleanup\tmock_port_free\tFAIL\tport=%s\n' "$MOCK_PORT" >> "$RESULTS_TSV"
    cleanup_failed=1
  fi

  echo "evidence_dir=$E2E_ROOT original_rc=$rc cleanup_failed=$cleanup_failed" >> "$report"
  rm -rf "$BUILD_DIR"
  if [ "$rc" -ne 0 ]; then
    exit "$rc"
  fi
  if [ "$cleanup_failed" -ne 0 ]; then
    exit 1
  fi
  exit 0
}
trap cleanup EXIT

# Start owned goa server inside the isolated project directory.
(
  cd "$PROJ_DIR"
  HOME="$OS_HOME_DIR" GOA_HOME="$HOME_DIR" exec "$GOA_BIN_RESOLVED" server --server-addr "127.0.0.1:$WEB_PORT"
) > "$E2E_ROOT/webui.log" 2>&1 &
WEB_PID=$!

SESSION_URL=""
for _ in $(seq 1 60); do
  SESSION_URL="$(curl -s -o /dev/null -w '%{redirect_url}' "http://127.0.0.1:$WEB_PORT/" 2>/dev/null || true)"
  [ -n "$SESSION_URL" ] && break
  sleep 0.5
done
if [ -z "$SESSION_URL" ]; then
  echo "FAIL: goa server did not answer / on port $WEB_PORT" >&2
  exit 1
fi
case "$SESSION_URL" in
  /*) SESSION_URL="http://127.0.0.1:$WEB_PORT$SESSION_URL" ;;
esac
export SESSION_URL REPO_ROOT SCRIPT_DIR

python3 - <<'PY'
import base64
import glob
import hashlib
import json
import os
import re
import subprocess
import sys
import time

sys.path.insert(0, os.environ["SCRIPT_DIR"])
from webui_driver import WebUIDriver, DriverError, sel

E2E_ROOT = os.environ["E2E_ROOT"]
PROJ_DIR = os.environ["PROJ_DIR"]
HOME_DIR = os.environ["HOME_DIR"]
REPO_ROOT = os.environ["REPO_ROOT"]
SESSION_URL = os.environ["SESSION_URL"]
SESSION = os.environ["AGENT_BROWSER_SESSION"]
WEB_PORT = int(os.environ["WEB_PORT"])
AB = os.environ["AGENT_BROWSER_BIN"]
MOCK_LOG = os.environ["MOCK_LOG"]

d = WebUIDriver(AB, SESSION, E2E_ROOT, cdp_prep_bin=os.environ["CDP_PREP_BIN"])


def sha256(path):
    with open(path, "rb") as f:
        return hashlib.sha256(f.read()).hexdigest()


def chat_requests():
    if not os.path.exists(MOCK_LOG):
        return 0
    txt = open(MOCK_LOG, "r", encoding="utf-8", errors="replace").read()
    return txt.count("POST /v1/chat/completions")


def run_dirs():
    root = os.path.join(PROJ_DIR, ".goa", "orchestrator")
    if not os.path.isdir(root):
        return []
    return [os.path.join(root, d) for d in sorted(os.listdir(root))
            if os.path.isfile(os.path.join(root, d, "events.jsonl"))]


def read_yaml_json(path):
    p = subprocess.run(
        ["/usr/bin/ruby", "-ryaml", "-rjson", "-e", "print JSON.generate(YAML.load_file(ARGV[0]))", path],
        capture_output=True, text=True, timeout=15,
    )
    if p.returncode != 0:
        raise RuntimeError(f"ruby YAML read failed for {path}: {p.stderr}")
    return json.loads(p.stdout)


def wait_no_overlay(desc, timeout=20):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        st = d.page_state()
        if not st.get("overlay"):
            d.pass_(desc, f"overlay={st.get('overlay')} plane={st.get('plane')}")
            return st
        time.sleep(0.35)
    d.fail(desc, "overlay still active")


def wait_run_finished_on_disk(min_count, timeout=120):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        done = []
        for ddir in run_dirs():
            evp = os.path.join(ddir, "events.jsonl")
            try:
                txt = open(evp, "r", encoding="utf-8", errors="replace").read()
            except OSError:
                continue
            if '"type":"run_finished"' in txt:
                done.append(ddir)
        if len(done) >= min_count:
            return done
        time.sleep(0.5)
    d.fail(f"run_finished_on_disk_{min_count}", f"only {len(done)} finished runs on disk after {timeout}s")


def verify_run_case(template, objective, worker_think, label, b64_expected):
    runs_dir = os.path.join(PROJ_DIR, ".goa", "orchestrator")
    ev_copy = os.path.join(E2E_ROOT, "events", f"{label}_events.jsonl")
    rep_path = os.path.join(E2E_ROOT, "events", f"{label}_report.json")
    cmd = [
        sys.executable, os.path.join(REPO_ROOT, "e2e", "verify_run.py"),
        "--runs-dir", runs_dir,
        "--objective", objective,
        "--template", template,
        "--provider", "mock",
        "--orch-model", "mock-orch",
        "--orch-thinking", "xhigh",
        "--worker-model", "mock-work",
        "--worker-thinking", worker_think,
        "--forbid-model", "mock-chat",
        "--expect-b64", b64_expected,
        "--copy-events-to", ev_copy,
        "--report-json", rep_path,
    ]
    # locate exact artifact inside resolved project dir
    p = subprocess.run(cmd, capture_output=True, text=True, timeout=60)
    d.check(f"{label}_events_verified", p.returncode == 0, (p.stdout or p.stderr)[-260:])
    art = os.path.join(PROJ_DIR, "worker-artifact.txt")
    raw = open(art, "rb").read() if os.path.exists(art) else b"<missing>"
    expected = base64.b64decode(b64_expected)
    d.check(f"{label}_artifact_exact_bytes", raw == expected, f"bytes={len(raw)} expected={len(expected)}")


try:
    # ---------------------------------------------------------------- boot
    d.scenario = "webui_boot"
    rc, out, err = d.ab(["open", SESSION_URL], timeout=40)
    d.check("browser_open", rc == 0, f"rc={rc} {err[:120]}")
    d.ab(["set", "viewport", "1600", "1100"])
    d.focus_grid()

    deadline = time.monotonic() + 40
    live = False
    while time.monotonic() < deadline:
        rc, out, err = d.ab(["eval", "(document.getElementById('status')||{dataset:{}}).dataset.state || ''"])
        if out.strip('"') == "live":
            live = True
            break
        time.sleep(0.4)
    d.check("status_live", live, "status data-state=live")

    actual_url = d.eval_js("location.href")
    d.bring_to_front(actual_url)
    d.focus_grid()
    st = d.page_state()
    d.check("default_blocks_plane", st.get("plane") == "blocks", f"plane={st.get('plane')}")
    d.wait_for(r"\(mock\) mock-chat", timeout=30, target="grid", desc="status_bar_shows_(mock)_mock-chat")

    # ------------------------------------------------- picker + zero-write cancel
    d.scenario = "web_picker_and_zero_write_cancel"
    home_cfg_path = os.path.join(HOME_DIR, ".goa", "config.yaml")
    proj_cfg_path = os.path.join(PROJ_DIR, ".goa", "config.yaml")
    home_sha0 = sha256(home_cfg_path)
    proj_sha0 = sha256(proj_cfg_path)
    chat0 = chat_requests()

    d.submit_command("/orchestrate:new")
    st, _ = d.wait_for("Orchestration template:", timeout=20, desc="picker_opens")
    d.check("picker_is_overlay_mode", st.get("overlay") is True, f"overlay={st.get('overlay')}")
    d.wait_for(sel("alpha-pre (default)"), timeout=10, desc="picker_default_highlighted")
    st, _ = d.wait_for("Legacy roles / active model", timeout=10, desc="picker_has_legacy_entry")
    st, _ = d.wait_for(re.escape("+ New template"), timeout=10, desc="picker_has_new_template_entry")
    st, _ = d.wait_for("create a template and return here to select it", timeout=10, desc="picker_new_template_description")
    grid_picker = st["grid"]
    d.check("picker_grid_has_no_cursor_marker_leak", "_pi:c" not in grid_picker, "no APC cursor marker text in picker grid")
    with open(os.path.join(E2E_ROOT, "picker_initial.txt"), "w", encoding="utf-8") as f:
        f.write(grid_picker)
    ia = grid_picker.find("alpha-pre (default)")
    il = grid_picker.find("Legacy roles / active model")
    inn = grid_picker.find("+ New template")
    d.check("picker_sorted_order", 0 <= ia < il < inn, f"idx alpha={ia} legacy={il} new={inn}")
    d.screenshot("01_picker")

    # Picker -> + New template -> roles-first draft -> Continue -> topology -> Cancel -> picker -> Escape.
    d.type_text("create a template and return")
    d.wait_for(sel("+ New template"), timeout=15, desc="picker_filter_new_template_cursor")
    d.press_key("Enter")
    d.wait_for("Template ID", timeout=15, desc="wizard_template_id_prompt")
    d.type_text("draft-cancel")
    d.press_key("Enter")
    d.wait_for(r"Template roles \(draft-cancel\):", timeout=15, desc="wizard_roles_first_list")
    st, _ = d.wait_for(sel("+ Add role"), timeout=15, desc="wizard_roles_add_cursor")
    d.check("wizard_roles_continue_row_shown", "finish editing draft roles" in st["grid"], "Continue row missing on create roles list")
    d.type_text("finish editing draft")
    d.wait_for(sel("Continue"), timeout=15, desc="wizard_roles_continue_cursor")
    d.press_key("Enter")
    d.wait_for("Template topology:", timeout=15, desc="wizard_topology_prompt")
    d.press_key("Enter")
    d.wait_for("New template draft-cancel:", timeout=15, desc="hub_open_for_draft_cancel")
    d.type_text("discard changes without saving")
    d.wait_for(sel("Cancel"), timeout=15, desc="hub_cancel_cursor")
    d.press_key("Enter")
    d.wait_for("Orchestration template:", timeout=15, desc="cancel_returns_to_picker")
    d.press_key("Escape")
    wait_no_overlay("escape_closes_picker")
    d.press_key("Escape")
    time.sleep(0.5)

    d.check("cancel_home_config_sha256_unchanged", sha256(home_cfg_path) == home_sha0, home_sha0)
    d.check("cancel_project_config_sha256_unchanged", sha256(proj_cfg_path) == proj_sha0, proj_sha0)
    d.check("cancel_zero_runs_started", len(run_dirs()) == 0, f"run_dirs={run_dirs()}")
    d.check("cancel_zero_llm_requests", chat_requests() == chat0, f"chat_requests={chat_requests()}")

    # -------------------------------------- shared wizard create + role editor + save
    d.scenario = "web_wizard_create_and_role_editor"
    d.submit_command("/orchestrate:new")
    d.wait_for("Orchestration template:", timeout=20, desc="picker_reopened")
    d.type_text("create a template and return")
    d.wait_for(sel("+ New template"), timeout=15, desc="picker_filter_new_template_cursor_2")
    d.press_key("Enter")
    d.wait_for("Template ID", timeout=15, desc="wizard_template_id_prompt_2")
    d.type_text("bad:id")
    d.press_key("Enter")
    d.wait_for("Invalid template ID", timeout=15, target="transcript", desc="invalid_template_id_rejected")
    d.wait_for("Template ID", timeout=15, desc="wizard_template_id_reprompt")

    d.type_text("web-new")
    d.press_key("Enter")
    d.wait_for(r"Template roles \(web-new\):", timeout=15, desc="roles_first_list_web_new")

    # Roles-first create list -> known-role preset dropdown -> add orchestrator (mock-orch / xhigh).
    d.type_text("choose a known role")
    d.wait_for(sel("+ Add role"), timeout=15, desc="roles_add_role_cursor_orch")
    d.press_key("Enter")
    d.wait_for(r"Add role \(web-new\):", timeout=15, desc="known_role_dropdown_orch")
    d.wait_for(sel("orchestrator"), timeout=15, desc="known_role_orchestrator_preselected")
    d.press_key("Enter")
    d.wait_for(r"Role model \(orchestrator\):", timeout=15, desc="role_model_prompt_orch")
    d.type_text("mock-orch")
    d.wait_for(sel("mock-orch"), timeout=15, desc="role_model_cursor_orch")
    d.press_key("Enter")
    d.wait_for(r"Role thinking level \(orchestrator\):", timeout=15, desc="role_thinking_prompt_orch")
    d.type_text("xhigh")
    d.wait_for(sel("xhigh"), timeout=15, desc="role_thinking_cursor_orch")
    d.press_key("Enter")
    d.wait_for(r"Role prompt \(orchestrator\):", timeout=15, desc="role_prompt_preset_orch")
    d.type_text("orchestration orchestrator")
    d.wait_for(sel("orchestration"), timeout=15, desc="role_prompt_orchestration_cursor_orch")
    d.press_key("Enter")
    d.wait_for(r"Template roles \(web-new\):", timeout=15, desc="role_list_after_orch_added")
    d.wait_for(r"mock/mock-orch · xhigh", timeout=15, desc="role_list_orchestrator_binding_rendered")

    # Add custom worker role via Custom role name… dropdown (mock-work / medium).
    d.type_text("choose a known role")
    d.wait_for(sel("+ Add role"), timeout=15, desc="roles_add_role_cursor_worker")
    d.press_key("Enter")
    d.wait_for(r"Add role \(web-new\):", timeout=15, desc="known_role_dropdown_worker")
    d.type_text("enter a custom role name")
    d.wait_for(sel("Custom role name"), timeout=15, desc="known_role_custom_row_cursor")
    d.press_key("Enter")
    d.wait_for("Role name", timeout=15, desc="role_name_prompt_worker")
    d.type_text("worker")
    d.press_key("Enter")
    d.wait_for(r"Role model \(worker\):", timeout=15, desc="role_model_prompt_worker")
    d.type_text("mock-work")
    d.wait_for(sel("mock-work"), timeout=15, desc="role_model_cursor_worker")
    d.press_key("Enter")
    d.wait_for(r"Role thinking level \(worker\):", timeout=15, desc="role_thinking_prompt_worker")
    d.type_text("medium")
    d.wait_for(sel("medium"), timeout=15, desc="role_thinking_cursor_worker")
    d.press_key("Enter")
    d.wait_for(r"Role prompt \(worker\):", timeout=15, desc="role_prompt_preset_worker")
    d.type_text("executor executor")
    d.wait_for(sel("executor"), timeout=15, desc="role_prompt_executor_cursor_worker")
    d.press_key("Enter")
    d.wait_for(r"Template roles \(web-new\):", timeout=15, desc="role_list_after_worker_added")
    d.wait_for(r"mock/mock-work · medium", timeout=15, desc="role_list_worker_binding_rendered")

    # Open worker role detail from highlighted role-list row -> verify thinking persisted.
    d.type_text("mock/mock-work")
    d.wait_for(sel("worker"), timeout=15, desc="role_list_worker_row_cursor")
    d.press_key("Enter")
    st, _ = d.wait_for("Role worker:", timeout=15, desc="role_editor_opens")
    d.check("role_editor_overlay_mode", st.get("overlay") is True, f"overlay={st.get('overlay')}")
    d.check("role_editor_grid_has_no_cursor_marker_leak", "_pi:c" not in st["grid"], "no APC cursor marker text in role editor grid")
    with open(os.path.join(E2E_ROOT, "role_editor_screen.txt"), "w", encoding="utf-8") as f:
        f.write(st["grid"])
    d.screenshot("03_role_editor")

    d.type_text("Thinking level")
    d.wait_for(sel("Thinking level"), timeout=15, desc="role_editor_thinking_item")
    d.press_key("Enter")
    d.wait_for("Role thinking level \\(worker\\):", timeout=15, desc="worker_thinking_selector_reopens")
    d.wait_for(sel("medium"), timeout=15, desc="worker_thinking_persisted_medium")
    d.screenshot("03b_worker_thinking_persisted")
    d.press_key("Escape")
    d.wait_for("Role worker:", timeout=15, desc="escape_thinking_back_to_role_editor")
    d.press_key("Escape")
    d.wait_for(r"Template roles \(web-new\):", timeout=15, desc="escape_role_editor_back_to_role_list")

    # Continue on create role list -> topology -> draft hub with both roles in Roles summary.
    d.type_text("finish editing draft")
    d.wait_for(sel("Continue"), timeout=15, desc="role_list_continue_cursor_web_new")
    d.press_key("Enter")
    d.wait_for("Template topology:", timeout=15, desc="topology_prompt_web_new")
    d.type_text("hub")
    d.wait_for(sel("hub"), timeout=15, desc="topology_hub_cursor_web_new")
    d.press_key("Enter")
    d.wait_for("New template web-new:", timeout=15, desc="hub_open_web_new")
    st, _ = d.wait_for(r"2 role\(s\): orchestrator, worker", timeout=10, desc="hub_roles_summary_counts_both_roles")
    d.check("hub_grid_has_title_and_roles_summary",
            "New template web-new:" in st["grid"] and "2 role(s): orchestrator, worker" in st["grid"],
            "hub grid missing title or Roles summary")
    with open(os.path.join(E2E_ROOT, "configured_hub_screen.txt"), "w", encoding="utf-8") as f:
        f.write(st["grid"])
    d.screenshot("02_configured_hub")

    d.type_text("Save template")
    d.wait_for(sel("Save template"), timeout=15, desc="hub_save_cursor")
    d.press_key("Enter")
    d.wait_for("Orchestration template:", timeout=15, desc="save_returns_to_picker")
    st, _ = d.wait_for(sel("web-new"), timeout=15, desc="created_web_new_preselected")
    g2 = st["grid"]
    with open(os.path.join(E2E_ROOT, "picker_after_create.txt"), "w", encoding="utf-8") as f:
        f.write(g2)
    ia = g2.find("alpha-pre (default)")
    iw = g2.find("web-new")
    il = g2.find("Legacy roles / active model")
    inn = g2.find("+ New template")
    d.check("picker_order_after_create", 0 <= ia < iw < il < inn, f"idx alpha={ia} web-new={iw} legacy={il} new={inn}")
    d.check("new_template_not_default", "web-new (default)" not in g2, "alpha-pre remains default")
    d.screenshot("04_picker_after_create")

    # Verify persistence on disk right after save.
    hy = read_yaml_json(home_cfg_path)
    wn = (hy.get("orchestrator") or {}).get("templates", {}).get("web-new") or {}
    roles = wn.get("roles") or {}
    d.check("disk_web_new_persisted", wn.get("topology") == "hub"
            and roles.get("orchestrator", {}).get("model") == "mock-orch"
            and roles.get("orchestrator", {}).get("thinking_level") == "xhigh"
            and roles.get("worker", {}).get("model") == "mock-work"
            and roles.get("worker", {}).get("thinking_level") == "medium"
            and bool(roles.get("orchestrator", {}).get("prompt"))
            and bool(roles.get("worker", {}).get("prompt")),
            json.dumps(roles))
    d.check("disk_default_template_unchanged", hy.get("orchestrator", {}).get("default_template") == "alpha-pre",
            str(hy.get("orchestrator", {}).get("default_template")))
    d.check("home_active_model_unchanged_after_save", hy.get("active_model") == "mock-chat", str(hy.get("active_model")))

    # Select web-new -> Objective prompt -> empty objective rejected -> zero runs.
    d.type_text("web-new")
    d.wait_for(sel("web-new"), timeout=15, desc="picker_select_web_new_cursor")
    d.press_key("Enter")
    d.wait_for(r"┨\s*Objective\s*┠", timeout=15, desc="selecting_template_prompts_objective")
    d.press_key("Control+c")
    cancel_deadline = time.monotonic() + 15
    prompt_closed = False
    while time.monotonic() < cancel_deadline:
        st = d.page_state()
        if not re.search(r"┨\s*Objective\s*┠", st["grid"]):
            prompt_closed = True
            break
        time.sleep(0.3)
    d.check("objective_prompt_cancelled", prompt_closed, "Ctrl+C on empty Objective prompt closed input")
    time.sleep(1)
    d.check("cancelled_objective_started_zero_runs", len(run_dirs()) == 0, f"run_dirs={run_dirs()}")

    # ------------------------------------------------ mock orchestration via picker
    d.scenario = "web_mock_orchestration_run"
    d.submit_command("/orchestrate:new")
    d.wait_for("Orchestration template:", timeout=20, desc="picker_for_run")
    d.type_text("web-new")
    d.wait_for(sel("web-new"), timeout=15, desc="picker_run_select_web_new_cursor")
    d.press_key("Enter")
    d.wait_for(r"┨\s*Objective\s*┠", timeout=15, desc="objective_prompt_for_run")

    OBJ1 = "WebUI deterministic run WEBUI1 with template web-new writes artifact"
    d.type_text(OBJ1)
    d.wait_for(re.escape(OBJ1[-25:]), timeout=10, target="grid", desc="objective_text_echoed")
    d.press_key("Enter")

    d.wait_for("ORCHESTRATOR_SYNTHESIS_OK", timeout=90, target="transcript", desc="dom_renders_synthesis_text")
    wait_run_finished_on_disk(1, timeout=30)
    # Persistent per-role footer rows after run finish (simplified single chat + stats layout):
    # line 1 keeps workdir/mode badge; role rows keep showing per-role model + level with stats,
    # while session active_model itself stays mock-chat (verified on disk below).
    d.wait_for(r"Orchestrator:.*\(mock\) mock-orch", timeout=20, target="grid", desc="footer_role_orchestrator_model_after_run")
    d.wait_for(r"Worker:.*\(mock\) mock-work", timeout=20, target="grid", desc="footer_role_worker_model_after_run")
    d.wait_for(r"YOLO", timeout=20, target="grid", desc="status_bar_mode_badge_yolo_after_run")
    st = d.page_state()
    with open(os.path.join(E2E_ROOT, "dom_blocks_run1.txt"), "w", encoding="utf-8") as f:
        f.write(st["blocks"])
    with open(os.path.join(E2E_ROOT, "grid_run1.txt"), "w", encoding="utf-8") as f:
        f.write(st["grid"])
    d.check("run1_dom_or_vt_synthesis", "ORCHESTRATOR_SYNTHESIS_OK" in st["transcript"],
            f"in_blocks={'ORCHESTRATOR_SYNTHESIS_OK' in st['blocks']} in_grid={'ORCHESTRATOR_SYNTHESIS_OK' in st['grid']} blocks_len={len(st['blocks'])}")
    d.scroll_bottom()
    time.sleep(0.4)
    d.screenshot("05_completed_run")

    b64 = base64.b64encode(b"MOCK_WORKER_ARTIFACT_OK\n").decode()
    verify_run_case("web-new", OBJ1, "medium", "run1_web_new", b64)

    hy = read_yaml_json(home_cfg_path)
    py = read_yaml_json(proj_cfg_path)
    d.check("active_model_isolated_home_after_run", hy.get("active_model") == "mock-chat", str(hy.get("active_model")))
    d.check("active_model_isolated_project_after_run", py.get("active_model") == "mock-chat", str(py.get("active_model")))

    # ------------------------------------- literal /orchestrate :template:review run
    d.scenario = "web_literal_template_run"
    OBJ2 = "WebUI literal run REVIEW2 with template review"
    d.submit_command("/orchestrate :template:review")
    d.wait_for(r"┨\s*Objective\s*┠", timeout=20, desc="literal_marker_prompts_objective")
    d.type_text(OBJ2)
    d.wait_for(re.escape(OBJ2[-25:]), timeout=10, target="grid", desc="objective2_text_echoed")
    d.press_key("Enter")
    d.wait_for("ORCHESTRATOR_SYNTHESIS_OK", timeout=90, target="transcript", desc="literal_run_synthesis_rendered")
    wait_run_finished_on_disk(2, timeout=30)
    d.scroll_bottom()
    time.sleep(0.4)
    d.screenshot("06_literal_completed_run")
    verify_run_case("review", OBJ2, "medium", "run2_literal_review", b64)

    d.pass_("webui_scenario_complete", f"evidence={E2E_ROOT}")
    print("ALL_WEBUI_SCENARIOS_DONE", flush=True)
except DriverError as exc:
    print(f"DRIVER_ERROR: {exc}", file=sys.stderr, flush=True)
    sys.exit(1)
PY
