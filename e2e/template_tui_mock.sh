#!/usr/bin/env bash
# Deterministic native TUI orchestration-template e2e (spec §12.1).
#
# Uses e2e/ptydrive + e2e/mockllm/server.py against isolated projects and an
# isolated GOA_HOME (never touches ~/.goa). Proves:
#   A. Invalid template ID, Escape on wizard prompts, and cancelling
#      /orchestrate's "+ New template" write ZERO bytes to config files and
#      start zero runs.
#   B. /config CRUD (view, create, edit, set default, delete) through the shared
#      draft editor, sorted picker with default marker / Legacy / "+ New template",
#      picker "+ New template" create->preselect->cancel without starting a run,
#      active session model isolation, and literal "/orchestrate :template:review"
#      mock run (delegate + worker write + synthesis + run_finished ok=true,
#      event records, and exact artifact bytes).
#   C. Literal "/orchestrate new :template:gamma-new" variant run on a fresh
#      isolated project with distinct template role bindings.
#
# Env overrides:
#   E2E_ROOT   evidence directory (default: mktemp under /tmp)
#   GOA_BIN    goa binary path (default: built into a temp dir by this script)
#   SKIP_BUILD set 1 to reuse existing GOA_BIN and PTYDRIVE without rebuilding
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd -P)"
cd "$REPO_ROOT"

E2E_ROOT="${E2E_ROOT:-$(mktemp -d "${TMPDIR:-/tmp}/goa-tpl-tui-e2e.XXXXXX")}"
mkdir -p "$E2E_ROOT"
E2E_ROOT="$(cd "$E2E_ROOT" && pwd -P)"
RESULTS_TSV="$E2E_ROOT/results.tsv"
if [ ! -f "$RESULTS_TSV" ]; then
  printf 'scenario\tassertion\tstatus\tdetail\n' > "$RESULTS_TSV"
fi

record() {
  # scenario, assertion, status, detail (detail flattened to one TSV-safe line)
  local detail
  detail="$(printf '%s' "${4:-}" | tr '\t\n' '  ')"
  printf '%s\t%s\t%s\t%s\n' "$1" "$2" "$3" "$detail" >> "$RESULTS_TSV"
}
fail() {
  record "${CURRENT_SCENARIO:-setup}" "${1:-assertion}" "FAIL" "${2:-see logs}"
  echo "FAIL [$CURRENT_SCENARIO]: $1 -- $2" >&2
  exit 1
}
pass() {
  record "$1" "$2" "PASS" "${3:-}"
  echo "PASS [$1] $2 ${3:-}"
}

BUILD_DIR="$(mktemp -d "${TMPDIR:-/tmp}/goa-tpl-tui-build.XXXXXX")"
GOA_BIN="${GOA_BIN:-$BUILD_DIR/goa}"
PTYDRIVE="${PTYDRIVE:-$BUILD_DIR/ptydrive}"
if [ "${SKIP_BUILD:-0}" != "1" ]; then
  (cd "$REPO_ROOT" && go build -o "$GOA_BIN" ./cmd/goa)
  (cd "$REPO_ROOT/e2e/ptydrive" && go build -o "$PTYDRIVE" .)
fi

MOCK_PID=""
MOCK_PORT=""
MOCK_LOG=""
CURRENT_SCENARIO="setup"
PTYS_RUNNING=0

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

free_port() {
  python3 - <<'PY'
import socket
with socket.socket() as s:
    s.bind(("127.0.0.1", 0))
    print(s.getsockname()[1])
PY
}

cleanup() {
  local rc=$?
  local cleanup_report="$E2E_ROOT/cleanup.txt"
  : > "$cleanup_report"
  if [ -n "$MOCK_PID" ]; then
    if kill -0 "$MOCK_PID" 2>/dev/null; then
      kill "$MOCK_PID" 2>/dev/null || true
      for _ in 1 2 3 4 5 6 7 8 9 10; do
        kill -0 "$MOCK_PID" 2>/dev/null || break
        sleep 0.1
      done
      if kill -0 "$MOCK_PID" 2>/dev/null; then
        kill -9 "$MOCK_PID" 2>/dev/null || true
      fi
    fi
    wait "$MOCK_PID" 2>/dev/null || true
    if ps -p "$MOCK_PID" >/dev/null 2>&1; then
      echo "mock_pid $MOCK_PID STILL_ALIVE" >> "$cleanup_report"
      record "cleanup" "mock_server_stopped" "FAIL" "pid=$MOCK_PID"
    else
      echo "mock_pid $MOCK_PID stopped" >> "$cleanup_report"
      record "cleanup" "mock_server_stopped" "PASS" "pid=$MOCK_PID"
    fi
  fi
  if [ -n "$MOCK_PORT" ] && [ "$(port_free "$MOCK_PORT")" = "yes" ]; then
    echo "port $MOCK_PORT free" >> "$cleanup_report"
    record "cleanup" "mock_port_free" "PASS" "port=$MOCK_PORT"
  elif [ -n "$MOCK_PORT" ]; then
    echo "port $MOCK_PORT still bound" >> "$cleanup_report"
    record "cleanup" "mock_port_free" "FAIL" "port=$MOCK_PORT"
  fi
  if ps -eo args | grep -F "$PTYDRIVE" | grep -v grep >/dev/null 2>&1; then
    echo "ptydrive process still running" >> "$cleanup_report"
    record "cleanup" "no_owned_ptydrive_running" "FAIL" ""
  else
    echo "no ptydrive process running" >> "$cleanup_report"
    record "cleanup" "no_owned_ptydrive_running" "PASS" ""
  fi
  if [ -n "${GOA_BIN:-}" ] && [ -d "$BUILD_DIR" ]; then
    rm -rf "$BUILD_DIR"
  fi
  echo "evidence_dir=$E2E_ROOT (exit_rc=$rc)" >> "$cleanup_report"
}
trap cleanup EXIT

count_chat_requests() {
  if [ -f "$MOCK_LOG" ]; then
    grep -c "POST /v1/chat/completions" "$MOCK_LOG" || true
  else
    echo 0
  fi
}

strip_log() {
  python3 - "$1" "$2" <<'PY'
import re, sys
data = open(sys.argv[1], "rb").read().decode("utf-8", "replace")
s = re.sub(r"\x1b\[[0-9;?<>=!]*[a-zA-Z]|\x1b\][^\x07]*\x07|\x1b_[^\x07]*\x07|\x1b[()][0-9A-Z]|\r", "", data)
open(sys.argv[2], "w", encoding="utf-8").write(s)
PY
}

STEPS=()
CR=$'\r'
ESC=$'\x1b'
exp() { STEPS+=(--expect "$1"); }
sel() { STEPS+=(--expect "$(python3 -c 'import re,sys; print(r"› (?:✓ )?" + re.escape(sys.argv[1]))' "$1")"); }
typ() { STEPS+=(--type "$1"); }
raw() { STEPS+=(--send-raw "$1"); }

# navigate_templates opens /config -> Orchestrator -> Templates.
navigate_templates() {
  expect_ready
  typ "/config"; raw "$CR"
  exp "Settings:"
  typ "Orchestrator"; raw "$CR"
  exp "Orchestrator settings:"
  typ "Templates"; raw "$CR"
  exp "Orchestrator templates:"
}
expect_ready() {
  exp "Connected to Mock"
}

# seed_fixture writes home and project configs plus mock script for a scenario dir.
seed_fixture() {
  local root="$1"
  python3 - "$root" "$MOCK_PORT" <<'PY'
import json, os, sys

root, port = sys.argv[1], int(sys.argv[2])
os.makedirs(root + "/home/.goa", mode=0o755, exist_ok=True)
os.makedirs(root + "/proj/.goa", mode=0o755, exist_ok=True)
os.makedirs(root + "/os_home", mode=0o755, exist_ok=True)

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
        "default_template": "review",
        "defaults": {"topology": "hub", "run_timeout": "5m", "activity_timeout": "2m"},
        "templates": {
            "alpha-pre": {"topology": "hub", "roles": {"orchestrator": role("mock-orch", "high"), "worker": role("mock-work", "low")}},
            "review": {"topology": "hub", "roles": {"orchestrator": role("mock-orch", "xhigh"), "worker": role("mock-work", "medium")}},
            "zeta-pre": {"topology": "fanout", "roles": {"worker": role("mock-work", "medium")}},
        },
    },
}
with open(root + "/home/.goa/config.yaml", "w") as f:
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
with open(root + "/proj/.goa/config.yaml", "w") as f:
    json.dump(proj_cfg, f, indent=2)
PY
}

# Write shared mock script fixture used by one mock server for the whole script.
start_mock_server() {
  MOCK_PORT="$(free_port)"
  MOCK_LOG="$E2E_ROOT/mock_requests.log"
  : > "$MOCK_LOG"
  # Preseed a global mock script that matches all mock scenarios.
  python3 - "$E2E_ROOT/mock_script.json" <<'PY'
import json, sys
script = {"rules": [
    {"model": "mock-orch", "match": "Specialist outputs:", "reply": "ORCHESTRATOR_SYNTHESIS_OK worker verified"},
    {"model": "mock-orch", "tool": {"id": "call_orch_delegate_1", "name": "delegate",
      "args": {"role": "worker", "task": "Write worker-artifact.txt with exact content MOCK_WORKER_ARTIFACT_OK followed by newline"}},
     "after_tool": "ORCHESTRATOR_INNER_DONE"},
    {"model": "mock-work", "tool": {"id": "call_worker_write_1", "name": "write",
      "args": {"path": "worker-artifact.txt", "content": "MOCK_WORKER_ARTIFACT_OK\n"}},
     "after_tool": "WORKER_DONE wrote worker-artifact.txt"},
]}
json.dump(script, open(sys.argv[1], "w"))
PY
  MOCK_LLM_PORT="$MOCK_PORT" MOCK_MODEL_ID="mock-chat" MOCK_SCRIPT="$E2E_ROOT/mock_script.json" \
    MOCK_LLM_LOG="$MOCK_LOG" python3 "$REPO_ROOT/e2e/mockllm/server.py" \
    > "$E2E_ROOT/mock_server.out" 2>&1 &
  MOCK_PID=$!
  python3 - "$MOCK_PORT" "$MOCK_PID" <<'PY'
import sys, time, urllib.request
port, pid = int(sys.argv[1]), int(sys.argv[2])
deadline = time.time() + 8
while time.time() < deadline:
    try:
        with urllib.request.urlopen(f"http://127.0.0.1:{port}/v1/models", timeout=1) as r:
            if r.status == 200:
                sys.exit(0)
    except Exception:
        time.sleep(0.1)
sys.stderr.write("mock server failed to become ready\n")
sys.exit(1)
PY
}

# Verify one completed mock orchestration run under a project directory.
verify_run_evidence() {
  local scen="$1" proj="$2" tmpl="$3" obj="$4" orch_model="$5" orch_think="$6" work_think="$7"
  python3 - "$proj" "$tmpl" "$obj" "$orch_model" "$orch_think" "$work_think" <<'PY'
import json, os, sys

proj, tmpl, obj, om, ot, wt = sys.argv[1:]
orch_root = os.path.join(proj, ".goa", "orchestrator")
assert os.path.isdir(orch_root), f"missing orchestrator dir in {proj}"
run_dirs = sorted(d for d in os.listdir(orch_root) if os.path.isfile(os.path.join(orch_root, d, "events.jsonl")))
matches = []
for d in run_dirs:
    evs = [json.loads(l) for l in open(os.path.join(orch_root, d, "events.jsonl")) if l.strip()]
    rs = [e for e in evs if e["type"] == "run_started"]
    if rs and (rs[0]["payload"].get("objective") == obj):
        matches.append((d, evs))
assert len(matches) == 1, f"expected 1 run for objective {obj!r}, found {len(matches)}"
rdir, evs = matches[0]

def one(pred, label):
    got = [e for e in evs if pred(e)]
    assert len(got) == 1, f"{label}: expected exactly 1 event, got {len(got)}"
    return got[0]

rs = one(lambda e: e["type"] == "run_started", "run_started")
rp = rs["payload"]
assert rp["config_source"] == "template", f"config_source={rp.get('config_source')}"
assert rp["template"] == tmpl, f"template={rp.get('template')} want {tmpl}"
assert rp["snapshot_version"] == 1, f"snapshot_version={rp.get('snapshot_version')}"
assert rp["topology"] == "hub", f"topology={rp.get('topology')}"
assert len(rp.get("config_digest", "")) == 64, "config_digest missing or wrong length"
rc = rp.get("resolved_config") or {}
assert "templates" not in rc and "default_template" not in rc, "resolved_config leaked catalog"
roles = rc.get("roles") or {}
assert roles.get("orchestrator", {}).get("model") == om, f"resolved orchestrator={roles.get('orchestrator')}"
assert roles.get("orchestrator", {}).get("thinking_level") == ot
assert roles.get("worker", {}).get("model") == "mock-work"
assert roles.get("worker", {}).get("thinking_level") == wt

starts = [e for e in evs if e["type"] == "agent_started"]
for e in starts:
    assert e.get("model") != "mock-chat", "role fell back to active session model mock-chat"
ost = [e for e in starts if e.get("role") == "orchestrator"]
wst = [e for e in starts if e.get("role") == "worker"]
assert ost and all(e["model"] == om and e["payload"].get("provider") == "mock" and e["payload"].get("thinking") == ot for e in ost), f"orchestrator starts={[(e['model'], e['payload']) for e in ost]}"
assert wst and all(e["model"] == "mock-work" and e["payload"].get("provider") == "mock" and e["payload"].get("thinking") == wt for e in wst), f"worker starts={[(e['model'], e['payload']) for e in wst]}"

tcalls = [e for e in evs if e["type"] == "agent_tool_call" and not (e.get("payload") or {}).get("is_delta")]
deleg = [e for e in tcalls if (e["payload"]).get("tool") == "delegate"]
assert len(deleg) == 1, f"expected 1 delegate tool call, got {len(deleg)}"
dargs = json.loads(deleg[0]["payload"]["input"])
assert dargs.get("role") == "worker", f"delegate role={dargs.get('role')}"
did = deleg[0]["payload"]["call_id"]

tres = [e for e in evs if e["type"] == "agent_tool_result"]
dres = [e for e in tres if (e["payload"]).get("call_id") == did]
assert len(dres) == 1 and dres[0]["payload"].get("ok") is True, f"delegate result not ok: {dres}"

wcalls = [e for e in tcalls if e.get("role") == "worker" and (e["payload"]).get("tool") == "write"]
assert len(wcalls) == 1, f"expected 1 worker write call, got {len(wcalls)}"
wid = wcalls[0]["payload"]["call_id"]
wres = [e for e in tres if (e["payload"]).get("call_id") == wid]
assert len(wres) == 1 and wres[0]["payload"].get("ok") is True, f"worker write result not ok: {wres}"

fin = [e for e in evs if e["type"] == "agent_finished"]
outcomes = [(e.get("role"), (e.get("payload") or {}).get("outcome")) for e in fin]
assert ("orchestrator", "ok") in outcomes and ("worker", "ok") in outcomes, f"agent_finished={outcomes}"
assert all(o == "ok" for _, o in outcomes), f"non-ok agent outcome in {outcomes}"

texts = "".join((e.get("payload") or {}).get("text", "") for e in evs if e["type"] == "agent_message")
assert "ORCHESTRATOR_SYNTHESIS_OK worker verified" in texts, "synthesis text missing in agent_message"
assert "WORKER_DONE wrote worker-artifact.txt" in texts, "worker reply text missing in agent_message"

rfin = [e for e in evs if e["type"] == "run_finished"]
assert len(rfin) == 1 and rfin[0]["payload"].get("ok") is True, f"run_finished={rfin}"

print(os.path.join(proj, "worker-artifact.txt"))
print(os.path.join(orch_root, rdir, "events.jsonl"))
PY
}

# -----------------------------------------------------------------------------
# Start shared mock LLM server
CURRENT_SCENARIO="setup"
start_mock_server
pass "setup" "mock_server_ready" "port=$MOCK_PORT pid=$MOCK_PID"

# -----------------------------------------------------------------------------
# Scenario A: negative paths write zero config bytes and start zero runs
CURRENT_SCENARIO="tui_zero_write_negative"
A_ROOT="$E2E_ROOT/scenario_a"
seed_fixture "$A_ROOT"
HOME_CFG_A="$A_ROOT/home/.goa/config.yaml"
PROJ_CFG_A="$A_ROOT/proj/.goa/config.yaml"
HOME_SHA_BEFORE="$(shasum -a 256 "$HOME_CFG_A" | awk '{print $1}')"
PROJ_SHA_BEFORE="$(shasum -a 256 "$PROJ_CFG_A" | awk '{print $1}')"
CHAT_BEFORE="$(count_chat_requests)"

STEPS=()
navigate_templates
# Open + New template via its unique description (count-independent).
typ "create an orchestration template"
sel "+ New template"
raw "$CR"
exp "Template ID"
typ "bad:id"; raw "$CR"
exp "Invalid template ID"
# Escape on ID prompt returns straight to Orchestrator templates (single overlay).
raw "$ESC"
exp "Orchestrator templates:"
raw "$ESC"
exp "Orchestrator settings:"
raw "$ESC"
exp "Settings:"
raw "$ESC"
# Picker + New template draft cancelled via Escape on roles-first list, then picker cancelled.
typ "/orchestrate:new"; raw "$CR"
exp "Orchestration template:"
typ "create a template and return"
sel "+ New template"
raw "$CR"
exp "Template ID"
typ "never-saved-draft"; raw "$CR"
exp "Template roles \\(never-saved-draft\\):"
raw "$ESC"
exp "Orchestration template:"
raw "$ESC"

if HOME="$A_ROOT/os_home" GOA_HOME="$A_ROOT/home" "$PTYDRIVE" --bin "$GOA_BIN" --dir "$A_ROOT/proj" \
    --log "$A_ROOT/pty.raw" --timeout 90s --send-delay 400ms --settle 1s "${STEPS[@]}" \
    > "$A_ROOT/ptydrive.out" 2> "$A_ROOT/ptydrive.err"; then
  pass "$CURRENT_SCENARIO" "ptydrive_session_completed"
else
  fail "ptydrive_session_completed" "$(head -3 "$A_ROOT/ptydrive.err")"
fi
strip_log "$A_ROOT/pty.raw" "$A_ROOT/pty.stripped.txt"
python3 "$REPO_ROOT/e2e/vtscreen.py" "$A_ROOT/pty.raw" 200 50 > "$A_ROOT/screen_final.txt"

HOME_SHA_AFTER="$(shasum -a 256 "$HOME_CFG_A" | awk '{print $1}')"
PROJ_SHA_AFTER="$(shasum -a 256 "$PROJ_CFG_A" | awk '{print $1}')"
[ "$HOME_SHA_BEFORE" = "$HOME_SHA_AFTER" ] || fail "home_config_sha256_unchanged" "$HOME_SHA_BEFORE != $HOME_SHA_AFTER"
pass "$CURRENT_SCENARIO" "home_config_sha256_unchanged"
[ "$PROJ_SHA_BEFORE" = "$PROJ_SHA_AFTER" ] || fail "project_config_sha256_unchanged" "project config changed"
pass "$CURRENT_SCENARIO" "project_config_sha256_unchanged"
[ "$(count_chat_requests)" = "$CHAT_BEFORE" ] || fail "zero_llm_requests_on_cancel" "chat request count changed"
pass "$CURRENT_SCENARIO" "zero_llm_requests_on_cancel"
[ ! -d "$A_ROOT/proj/.goa/orchestrator" ] || [ -z "$(ls -A "$A_ROOT/proj/.goa/orchestrator" 2>/dev/null)" ] || fail "zero_runs_started" "run dirs exist"
pass "$CURRENT_SCENARIO" "zero_runs_started"

# -----------------------------------------------------------------------------
# Scenario B: full CRUD + picker + picker "+ New template" cancel + literal run
CURRENT_SCENARIO="tui_crud_picker_and_literal_run"
B_ROOT="$E2E_ROOT/scenario_b"
seed_fixture "$B_ROOT"

STEPS=()
navigate_templates

# Sorted order on /config list: alpha-pre, review (default), zeta-pre, + New template.
exp "› alpha-pre"
exp "review \\(default\\)"

# 1. View alpha-pre.
typ "alpha-pre"
sel "alpha-pre"
raw "$CR"
exp "Template alpha-pre:"
raw "$ESC"
exp "Orchestrator templates:"

# 2. Create gamma-new (hub: orchestrator mock-orch/xhigh, worker mock-work/medium; default on save).
typ "create an orchestration template"
sel "+ New template"
raw "$CR"
exp "Template ID"
typ "bad:id"; raw "$CR"
exp "Invalid template ID"
typ "gamma-new"; raw "$CR"
exp "Template roles \\(gamma-new\\):"

# Roles-first create list: add built-in orchestrator from known-role preset dropdown.
typ "choose a known role"; sel "+ Add role"; raw "$CR"
exp "Add role \\(gamma-new\\):"
raw "$CR"
exp "Role model \\(orchestrator\\):"
typ "mock-orch"; sel "mock-orch"; raw "$CR"
exp "Role thinking level \\(orchestrator\\):"
typ "xhigh"; sel "xhigh"; raw "$CR"
exp "Role prompt \\(orchestrator\\):"
typ "orchestration orchestrator"; sel "orchestration"; raw "$CR"
exp "Template roles \\(gamma-new\\):"

# Add custom worker role via Custom role name… dropdown row.
typ "choose a known role"; sel "+ Add role"; raw "$CR"
exp "Add role \\(gamma-new\\):"
typ "enter a custom role name"; sel "Custom role name"; raw "$CR"
exp "Role name"; typ "worker"; raw "$CR"
exp "Role model \\(worker\\):"
typ "mock-work"; sel "mock-work"; raw "$CR"
exp "Role thinking level \\(worker\\):"
typ "medium"; sel "medium"; raw "$CR"
exp "Role prompt \\(worker\\):"
typ "executor executor"; sel "executor"; raw "$CR"
exp "Template roles \\(gamma-new\\):"

# Continue on role list opens topology picker, then draft hub.
typ "finish editing draft"; sel "Continue"; raw "$CR"
exp "Template topology:"
typ "hub"; sel "hub"; raw "$CR"
exp "New template gamma-new:"

typ "keep current default"; sel "Default template"; raw "$CR"
exp "Default template on save:"
typ "Set as default"; sel "Set as default template"; raw "$CR"
exp "New template gamma-new:"
typ "Save template"; sel "Save template"; raw "$CR"
exp "Orchestrator templates:"

# 3. Edit alpha-pre worker thinking low -> high (ArrowUp after 'high' filter clamps to [high,xhigh] index 1).
typ "alpha-pre"; sel "alpha-pre"; raw "$CR"
exp "Template alpha-pre:"
typ "edit topology"; sel "Edit template"; raw "$CR"
exp "Edit template alpha-pre:"
typ "Roles"; sel "Roles"; raw "$CR"
exp "Template roles \\(alpha-pre\\):"
typ "mock/mock-work"; sel "worker"; raw "$CR"
exp "Role worker:"
typ "Thinking level"; sel "Thinking level"; raw "$CR"
exp "Role thinking level \\(worker\\):"
typ "high"
raw $'\x1b[A'
exp "› high"
raw "$CR"
exp "Role worker:"
typ "return without removing"; sel "Back to roles list"; raw "$CR"
exp "Template roles \\(alpha-pre\\):"
typ "finish editing draft"; sel "Done"; raw "$CR"
exp "Edit template alpha-pre:"
typ "Save template"; sel "Save template"; raw "$CR"
exp "Template alpha-pre:"
typ "mock/mock-work high"; sel "Role: worker"; raw "$CR"
exp "Template alpha-pre:"
raw "$ESC"
exp "Orchestrator templates:"

# 4. Set default to alpha-pre through list Default template action (distinct from gamma-new).
typ "Default template"; sel "Default template"; raw "$CR"
exp "Default template:"
typ "alpha-pre"; sel "alpha-pre"; raw "$CR"
exp "Orchestrator templates:"
exp "alpha-pre \\(default\\)"

# 5. Delete zeta-pre through detail confirmation.
typ "zeta-pre"; sel "zeta-pre"; raw "$CR"
exp "Template zeta-pre:"
typ "Delete template"; sel "Delete template"; raw "$CR"
exp $'Delete template zeta-pre\\?'
typ "confirm deletion"; sel "Yes"; raw "$CR"
exp "Orchestrator templates:"
typ "zeta-pre"
exp "no matches"
raw "$ESC"
exp "Orchestrator settings:"
raw "$ESC"
exp "Settings:"
raw "$ESC"

# 6. Picker via bare '/orchestrate': opens picker directly; default highlight alpha-pre, Legacy and + New template present.
typ "/orchestrate"; raw "$CR"
exp "Orchestration template:"
sel "alpha-pre (default)"
exp "Legacy roles / active model"
exp "create a template and return here to select it"

# 7. Picker '+ New template' cancel-draft returns to selection without run or write.
typ "create a template and return"
sel "+ New template"; raw "$CR"
exp "Template ID"; typ "cancel-draft"; raw "$CR"
exp "Template roles \\(cancel-draft\\):"
typ "finish editing draft"; sel "Continue"; raw "$CR"
exp "Template topology:"; typ "hub"; sel "hub"; raw "$CR"
exp "New template cancel-draft:"
typ "discard changes without saving"; sel "Cancel"; raw "$CR"
exp "Orchestration template:"
raw "$ESC"

# 8. Picker '+ New template' create pick-new -> preselected in picker -> ESC picker without run.
typ "/orchestrate:new"; raw "$CR"
exp "Orchestration template:"
typ "create a template and return"; sel "+ New template"; raw "$CR"
exp "Template ID"; typ "pick-new"; raw "$CR"
exp "Template roles \\(pick-new\\):"
typ "choose a known role"; sel "+ Add role"; raw "$CR"
exp "Add role \\(pick-new\\):"
typ "enter a custom role name"; sel "Custom role name"; raw "$CR"
exp "Role name"; typ "worker"; raw "$CR"
exp "Role model \\(worker\\):"
typ "mock-work"; sel "mock-work"; raw "$CR"
exp "Role thinking level \\(worker\\):"
typ "low"; sel "low"; raw "$CR"
exp "Role prompt \\(worker\\):"
typ "executor executor"; sel "executor"; raw "$CR"
exp "Template roles \\(pick-new\\):"
typ "finish editing draft"; sel "Continue"; raw "$CR"
exp "Template topology:"; typ "fanout"; sel "fanout"; raw "$CR"
exp "New template pick-new:"
typ "Save template"; sel "Save template"; raw "$CR"
exp "Orchestration template:"
sel "pick-new"
raw "$ESC"

# 9. Literal '/orchestrate :template:review' -> Objective prompt -> mock run.
typ "/orchestrate :template:review"; raw "$CR"
exp "Objective"
RUN1_OBJ="Deterministic mock run for template review ALPHA1"
typ "$RUN1_OBJ"; raw "$CR"

if HOME="$B_ROOT/os_home" GOA_HOME="$B_ROOT/home" "$PTYDRIVE" --bin "$GOA_BIN" --dir "$B_ROOT/proj" \
    --log "$B_ROOT/pty.raw" \
    --wait-file "$B_ROOT/proj/.goa/orchestrator/*/events.jsonl" \
    --wait-pattern '"type":"run_finished".*"ok":true' \
    --timeout 150s --send-delay 400ms --settle 2s "${STEPS[@]}" \
    > "$B_ROOT/ptydrive.out" 2> "$B_ROOT/ptydrive.err"; then
  pass "$CURRENT_SCENARIO" "ptydrive_session_completed"
else
  fail "ptydrive_session_completed" "$(head -3 "$B_ROOT/ptydrive.err")"
fi
strip_log "$B_ROOT/pty.raw" "$B_ROOT/pty.stripped.txt"
python3 "$REPO_ROOT/e2e/vtscreen.py" "$B_ROOT/pty.raw" 200 50 > "$B_ROOT/screen_final.txt"

# Persisted CRUD state assertions on home config.yaml.
ruby -ryaml -rjson -e '
d = YAML.load_file(ARGV[0])
o = d.fetch("orchestrator")
t = o.fetch("templates")
raise "zeta-pre not deleted" if t.key?("zeta-pre")
raise "cancel-draft persisted" if t.key?("cancel-draft")
raise "invalid ID persisted" if t.key?("bad id") || t.key?("bad:id")
raise "default_template wrong: #{o["default_template"]}" unless o["default_template"] == "alpha-pre"
gn = t.fetch("gamma-new")
raise "gamma-new topology" unless gn["topology"] == "hub"
raise "gamma-new roles" unless gn["roles"].size == 2 &&
  gn["roles"]["orchestrator"]["model"] == "mock-orch" &&
  gn["roles"]["orchestrator"]["thinking_level"] == "xhigh" &&
  gn["roles"]["orchestrator"]["provider"] == "mock" &&
  gn["roles"]["worker"]["model"] == "mock-work" &&
  gn["roles"]["worker"]["thinking_level"] == "medium"
raise "gamma-new role prompts empty" unless gn["roles"]["orchestrator"]["prompt"].to_s.length > 0 && gn["roles"]["worker"]["prompt"].to_s.length > 0
ap = t.fetch("alpha-pre")
raise "alpha-pre worker edit not persisted: #{ap["roles"]["worker"]}" unless ap["roles"]["worker"]["thinking_level"] == "high"
pn = t.fetch("pick-new")
raise "pick-new topology/roles" unless pn["topology"] == "fanout" && pn["roles"]["worker"]["model"] == "mock-work"
raise "home active_model changed" unless d["active_model"] == "mock-chat"
puts "home YAML verified"
' "$B_ROOT/home/.goa/config.yaml" || fail "home_yaml_crud_state" "home config mismatch"
pass "$CURRENT_SCENARIO" "crud_persisted_in_home_yaml"
pass "$CURRENT_SCENARIO" "invalid_id_and_cancel_drafts_not_persisted"
pass "$CURRENT_SCENARIO" "delete_removed_zeta_pre"
pass "$CURRENT_SCENARIO" "active_model_unchanged_in_home" "mock-chat"

# Picker sorted order / default marker / preselect evidence in rendered PTY frames.
python3 - "$B_ROOT/pty.stripped.txt" <<'PY'
import re, sys
s = open(sys.argv[1]).read()
frames = [m.start() for m in re.finditer(re.escape("Orchestration template:"), s)]
assert frames, "no Orchestration template picker rendered"
first = s[frames[0]:frames[0] + 1500]
collapsed = re.sub(r"[ ]{2,}", " | ", first)
order_tokens = ["alpha-pre (default) |", "default (built-in) |", "gamma-new |", "review |", "Legacy roles / active model |", "+ New template |"]
pos = [collapsed.find(t) for t in order_tokens]
assert all(p >= 0 for p in pos), f"picker items missing in {collapsed[:900]} positions={pos}"
assert pos == sorted(pos), f"picker not sorted / wrong layout: {pos} in {collapsed[:900]}"
assert "›" in collapsed and "alpha-pre (default)" in collapsed, "default highlight cursor missing"
assert "✓ pick-new" in s or "› pick-new" in s, "pick-new preselected highlight not rendered"
# Rendered role/model/thinking bindings in native TUI role summary rows.
assert "mock/mock-orch · xhigh" in s, "rendered orchestrator role binding (model + xhigh) missing"
assert "mock/mock-work · medium" in s, "rendered worker role binding (model + medium) missing"
assert "mock/mock-work · high" in s, "edited worker thinking binding (model + high) not rendered on role list"
assert "gamma-new (default)" in s, "gamma-new default marker not rendered after save"
vt = open(sys.argv[1].replace("pty.stripped.txt", "screen_final.txt")).read()
assert "orchestrator (mock-orch) started" in s, "rendered orchestrator start card missing in PTY transcript"
assert "worker (mock-work) started" in s, "rendered worker start card missing in PTY transcript"
assert "ORCHESTRATOR_SYNTHESIS_OK worker verified" in vt, "rendered synthesis text missing on final screen"
assert "mock-chat) started" not in s, "active session model started as a role"
PY
pass "$CURRENT_SCENARIO" "picker_sorted_default_legacy_and_new_rendered"
pass "$CURRENT_SCENARIO" "rendered_role_model_thinking_and_start_cards"
pass "$CURRENT_SCENARIO" "picker_new_template_preselect_and_cancel_no_run"
# Only ONE run directory must exist in scenario B (all picker cancels started none).
RUN_DIRS_B="$(find "$B_ROOT/proj/.goa/orchestrator" -mindepth 1 -maxdepth 1 -type d | wc -l | tr -d ' ')"
[ "$RUN_DIRS_B" = "1" ] || fail "only_explicit_literal_run_executed" "run dirs=$RUN_DIRS_B"
pass "$CURRENT_SCENARIO" "only_explicit_literal_run_executed" "count=1"

# Event + artifact verification for review run.
RUN1_INFO="$(verify_run_evidence "$CURRENT_SCENARIO" "$B_ROOT/proj" "review" "$RUN1_OBJ" "mock-orch" "xhigh" "medium")" || fail "run_events_review" "verify_run_evidence failed"
RUN1_ART="$(printf '%s\n' "$RUN1_INFO" | sed -n '1p')"
RUN1_EV="$(printf '%s\n' "$RUN1_INFO" | sed -n '2p')"
# Python below compares exact bytes (bash $(cat) would strip trailing newline).
python3 - "$RUN1_ART" <<'PY'
import sys
want = b"MOCK_WORKER_ARTIFACT_OK\n"
got = open(sys.argv[1], "rb").read()
assert got == want, f"artifact bytes {got!r} != {want!r}"
PY
mkdir -p "$E2E_ROOT/events"
cp "$RUN1_EV" "$E2E_ROOT/events/scenario_b_review_events.jsonl"
cp "$RUN1_ART" "$E2E_ROOT/events/scenario_b_worker-artifact.txt"
pass "$CURRENT_SCENARIO" "run_events_review" "delegate=1 ok=true bindings ok snapshot=1"
pass "$CURRENT_SCENARIO" "artifact_exact_bytes_review" "bytes=24"

# Assert project config active_model also untouched.
ruby -ryaml -e 'd = YAML.load_file(ARGV[0]); raise "project active_model changed" unless d["active_model"] == "mock-chat"' \
  "$B_ROOT/proj/.goa/config.yaml" || fail "active_model_unchanged_in_project" "project active_model changed"
pass "$CURRENT_SCENARIO" "active_model_unchanged_in_project" "mock-chat"

# -----------------------------------------------------------------------------
# Scenario C: literal 'new :template:' variant on fresh isolated project
CURRENT_SCENARIO="tui_new_space_template_run"
C_ROOT="$E2E_ROOT/scenario_c"
seed_fixture "$C_ROOT"
# Preseed gamma-hub in C home to match CRUD-created shape (xhigh vs high distinct role thinking).
ruby -ryaml -e '
path = ARGV[0]
d = YAML.load_file(path)
d["orchestrator"]["templates"]["gamma-hub"] = {
  "topology" => "hub",
  "roles" => {
    "orchestrator" => {"model" => "mock-orch", "provider" => "mock", "thinking_level" => "high"},
    "worker" => {"model" => "mock-work", "provider" => "mock", "thinking_level" => "low"}
  }
}
File.write(path, YAML.dump(d))
' "$C_ROOT/home/.goa/config.yaml"

STEPS=()
expect_ready
typ "/orchestrate new :template:gamma-hub"; raw "$CR"
exp "Objective"
RUN2_OBJ="Deterministic mock run for variant new template gamma-hub GAMMA2"
typ "$RUN2_OBJ"; raw "$CR"

if HOME="$C_ROOT/os_home" GOA_HOME="$C_ROOT/home" "$PTYDRIVE" --bin "$GOA_BIN" --dir "$C_ROOT/proj" \
    --log "$C_ROOT/pty.raw" \
    --wait-file "$C_ROOT/proj/.goa/orchestrator/*/events.jsonl" \
    --wait-pattern '"type":"run_finished".*"ok":true' \
    --timeout 60s --send-delay 400ms --settle 2s "${STEPS[@]}" \
    > "$C_ROOT/ptydrive.out" 2> "$C_ROOT/ptydrive.err"; then
  pass "$CURRENT_SCENARIO" "ptydrive_session_completed"
else
  fail "ptydrive_session_completed" "$(head -3 "$C_ROOT/ptydrive.err")"
fi
strip_log "$C_ROOT/pty.raw" "$C_ROOT/pty.stripped.txt"
python3 "$REPO_ROOT/e2e/vtscreen.py" "$C_ROOT/pty.raw" 200 50 > "$C_ROOT/screen_final.txt"

RUN2_INFO="$(verify_run_evidence "$CURRENT_SCENARIO" "$C_ROOT/proj" "gamma-hub" "$RUN2_OBJ" "mock-orch" "high" "low")" || fail "run_events_variant" "verify_run_evidence failed"
RUN2_ART="$(printf '%s\n' "$RUN2_INFO" | sed -n '1p')"
RUN2_EV="$(printf '%s\n' "$RUN2_INFO" | sed -n '2p')"
python3 - "$RUN2_ART" <<'PY'
import sys
want = b"MOCK_WORKER_ARTIFACT_OK\n"
got = open(sys.argv[1], "rb").read()
assert got == want, f"artifact bytes {got!r} != {want!r}"
PY
cp "$RUN2_EV" "$E2E_ROOT/events/scenario_c_gamma_hub_events.jsonl"
pass "$CURRENT_SCENARIO" "run_events_variant" "template=gamma-hub orch=high worker=low"
pass "$CURRENT_SCENARIO" "artifact_exact_bytes_variant"

echo "ALL DETERMINISTIC TUI TEMPLATE SCENARIOS PASSED — results: $RESULTS_TSV"
