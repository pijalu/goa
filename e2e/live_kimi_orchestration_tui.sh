#!/usr/bin/env bash
# live_kimi_orchestration_tui.sh — spec §13.4 live native TUI scenario.
#
# Opt-in ONLY: requires GOA_LIVE_KIMI_E2E=1 (never part of default LM Studio suite).
#
# Uses a preseeded non-secret template (kimi-tui-live, topology hub) in an isolated
# GOA_HOME and an isolated project directory:
#   orchestrator -> kimi-code / k3-1-pro (configured ID; wire k3.1-pro), thinking xhigh
#   worker       -> kimi-code / k3-2-flash (configured ID; wire k3.2-flash), thinking xhigh
#   active session model -> k3-256k (third distinct model, thinking off, forbidden in roles)
#
# The real Kimi API key is read from ~/.goa/config.yaml into process memory and
# exported ONLY as KIMI_CODE_API_KEY env for child goa processes. It is never
# written to YAML, source, logs, screenshots, or reports (verified by a binary
# scan of all files in $E2E_ROOT in the cleanup trap).
#
# Env overrides:
#   E2E_ROOT              evidence dir (default: unique mktemp dir under /tmp)
#   LIVE_TUI_TIMEOUT      ptydrive overall timeout (default: 420s)
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd -P)"
cd "$REPO_ROOT"

if [ "${GOA_LIVE_KIMI_E2E:-0}" != "1" ]; then
  echo "SKIP: live credentialed Kimi TUI e2e requires explicit opt-in GOA_LIVE_KIMI_E2E=1" >&2
  exit 2
fi

export LIVE_KIMI_REAL_HOME="${LIVE_KIMI_REAL_HOME:-$HOME}"

E2E_ROOT="${E2E_ROOT:-$(mktemp -d "${TMPDIR:-/tmp}/goa-live-kimi-tui.XXXXXX")}"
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
pass() { record "$1" "$2" "pass" "${3:-}"; }
fail_soft() { record "$1" "$2" "fail" "${3:-}"; OVERALL_FAIL=1; }

BUILD_DIR="$(mktemp -d "${TMPDIR:-/tmp}/goa-live-kimi-tui-build.XXXXXX")"
GOA_BIN="$BUILD_DIR/goa"
PTYDRIVE="$BUILD_DIR/ptydrive"
TEMPLATE_ID="${LIVE_TUI_TEMPLATE_ID:-kimi-tui-live}"

# Load key from real ~/.goa/config.yaml into shell memory/env only (never argv/logs).
KIMI_CODE_API_KEY="$(/usr/bin/ruby -ryaml -e '
base = ENV["LIVE_KIMI_REAL_HOME"] || Dir.home
c = YAML.load_file(File.join(base, ".goa", "config.yaml"))
ps = c["providers"]
p = ps.is_a?(Array) ? ps.find { |x| x["id"] == "kimi-code" } : ps["kimi-code"]
abort("kimi-code api_key missing") unless p && p["api_key"] && !p["api_key"].empty?
print p["api_key"]
')" || { echo "FAIL: could not read kimi-code api_key from ~/.goa/config.yaml" >&2; rm -rf "$BUILD_DIR"; exit 2; }
export KIMI_CODE_API_KEY

OVERALL_FAIL=0

cleanup() {
  local rc=$?
  trap - EXIT
  set +e
  local cleanup_failed=0
  local report="$E2E_ROOT/cleanup.txt"
  : > "$report"

  # 1. Stop any leftover process whose EXECUTABLE path lives under our $BUILD_DIR
  # (ptydrive or child goa) OR whose cwd is inside our isolated $PROJ_DIR.
  local kout
  kout="$(python3 - "$BUILD_DIR" "$E2E_ROOT" "$$" <<'PY'
import os, signal, subprocess, sys, time
bdir = sys.argv[1]
eroot = sys.argv[2]
self_pid = int(sys.argv[3])

def self_and_ancestors():
  fam = {os.getpid(), self_pid}
  cur = os.getpid()
  for _ in range(16):
      r = subprocess.run(["ps", "-p", str(cur), "-o", "ppid="], capture_output=True, text=True)
      s = r.stdout.strip()
      if not s.isdigit() or int(s) <= 1:
          break
      cur = int(s)
      fam.add(cur)
  return fam

FAM = self_and_ancestors()

def matching():
  out = subprocess.check_output(["ps", "-eo", "pid,args"], text=True, errors="replace").splitlines()
  pids = set()
  for line in out[1:]:
      s = line.strip()
      if not s:
          continue
      pid_s, _, args = s.partition(" ")
      if not pid_s.isdigit():
          continue
      pid = int(pid_s)
      if pid in FAM:
          continue
      first = args.strip().split(" ", 1)[0] if args.strip() else ""
      if first.startswith(bdir + os.sep):
          pids.add(pid)
  # Also any process whose current working directory is under $E2E_ROOT
  # (never matches shell itself because FAM is excluded).
  lr = subprocess.run(["lsof", "-nP", "-d", "cwd", "-Fpn"], capture_output=True, text=True)
  cur_pid = None
  for ln in lr.stdout.splitlines():
      if ln.startswith("p") and ln[1:].isdigit():
          cur_pid = int(ln[1:])
      elif ln.startswith("n") and cur_pid is not None and cur_pid not in FAM:
          cwd = ln[1:]
          if cwd == eroot or cwd.startswith(eroot + os.sep):
              pids.add(cur_pid)
  return sorted(pids)

initial = matching()
for p in initial:
  try: os.kill(p, signal.SIGTERM)
  except ProcessLookupError: pass
deadline = time.time() + 2.5
while time.time() < deadline and matching():
  time.sleep(0.1)
rem = matching()
for p in rem:
  try: os.kill(p, signal.SIGKILL)
  except ProcessLookupError: pass
time.sleep(0.3)
left = matching()
print("initial_pids=" + repr(initial))
print("remaining_pids=" + repr(left))
sys.exit(0 if not left else 1)
PY
)" || true
  printf '%s\n' "$kout" >> "$report"
  if printf '%s' "$kout" | grep -q "remaining_pids=\[\]"; then
    pass "cleanup" "no_owned_pty_or_goa_process_running" "$(printf '%s' "$kout" | tr '\n' ' ')"
  else
    record "cleanup" "no_owned_pty_or_goa_process_running" "fail" "$(printf '%s' "$kout" | tr '\n' ' ')"
    cleanup_failed=1
  fi

  # 2. Remove owned build dir and verify removed before credential scan.
  rm -rf "$BUILD_DIR"
  if [ ! -d "$BUILD_DIR" ]; then
    echo "build_dir $BUILD_DIR removed" >> "$report"
    pass "cleanup" "build_dir_removed" "$BUILD_DIR"
  else
    echo "build_dir $BUILD_DIR STILL_PRESENT" >> "$report"
    record "cleanup" "build_dir_removed" "fail" "$BUILD_DIR"
    cleanup_failed=1
  fi

  # 3. Credential-safety scan (key bytes absent from ALL evidence files; no api_key
  # in isolated YAML; real ~/.goa/config.yaml unchanged). Runs even on failure.
  local scan_out="" scan_rc=0
  scan_out="$(python3 "$SCRIPT_DIR/live_kimi_common.py" scan-credentials --root "$E2E_ROOT" 2>&1)" || scan_rc=$?
  printf '%s\n' "$scan_out" > "$E2E_ROOT/credential_scan.json"
  printf '%s\n' "$scan_out" >> "$report"
  if [ "$scan_rc" -eq 0 ]; then
    pass "cleanup" "credential_absence_and_real_config_unchanged" "$scan_out"
  else
    record "cleanup" "credential_absence_and_real_config_unchanged" "fail" "$scan_out"
    cleanup_failed=1
  fi

  unset KIMI_CODE_API_KEY || true
  echo "evidence_dir=$E2E_ROOT original_rc=$rc overall_fail=$OVERALL_FAIL cleanup_failed=$cleanup_failed" >> "$report"

  # Normalize any non-lowercase status tokens and count failures.
  local fail_rows
  fail_rows="$(python3 - "$RESULTS_TSV" <<'PY'
import sys
p = sys.argv[1]
rows = [l.rstrip("\n").split("\t") for l in open(p, encoding="utf-8") if l.strip()]
for r in rows[1:]:
  if len(r) >= 3:
      if r[2].upper() == "PASS":
          r[2] = "pass"
      elif r[2].upper() == "FAIL":
          r[2] = "fail"
with open(p, "w", encoding="utf-8") as f:
  for r in rows:
      f.write("\t".join(r) + "\n")
n_fail = sum(1 for r in rows[1:] if len(r) >= 3 and r[2] != "pass")
n_pass = sum(1 for r in rows[1:] if len(r) >= 3 and r[2] == "pass")
print(f"{n_pass}:{n_fail}")
PY
)"
  local npass="${fail_rows%%:*}" nfail="${fail_rows##*:}"
  echo "results_tsv_pass=$npass fail=$nfail" >> "$report"
  if [ "$nfail" != "0" ]; then
    OVERALL_FAIL=1
  fi

  if [ "$rc" -ne 0 ]; then
    exit "$rc"
  fi
  if [ "$cleanup_failed" -ne 0 ] || [ "${OVERALL_FAIL:-0}" -ne 0 ]; then
    exit 1
  fi
  exit 0
}
trap cleanup EXIT

# --- Build binaries -----------------------------------------------------------
(cd "$REPO_ROOT" && go build -o "$GOA_BIN" ./cmd/goa)
(cd "$REPO_ROOT/e2e/ptydrive" && go build -o "$PTYDRIVE" .)
pass "live_kimi_tui_setup" "binaries_built" "goa and ptydrive"

# --- Discover/preflight models and write non-secret isolated configs ----------
if python3 "$SCRIPT_DIR/live_kimi_common.py" setup --root "$E2E_ROOT" --template-id "$TEMPLATE_ID" --preseed 1 \
    > "$E2E_ROOT/setup.out" 2> "$E2E_ROOT/setup.err"; then
  pass "live_kimi_tui_setup" "isolated_non_secret_configs_written" "home and project config without api_key"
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
            parts.append(f"{p.get('wire_model')} http={p.get('http_status')} err={p.get('error')} echoes={p.get('model_echoes')} finish={p.get('finish_reasons')}")
print(" | ".join(parts)[:1000])
PY
)"
  fail_soft "live_kimi_tui_setup" "preflight_failed" "$err_detail"
  exit 1
fi

python3 - "$E2E_ROOT/diagnostics.json" "$RESULTS_TSV" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
ids = d["configured_model_ids"]
wires = d["wire_model_names"]
rows = [
    ("live_kimi_tui_setup", "configured_ids_and_wire_models_verified", "pass",
     f"orch={ids['orchestrator']}/{wires['orchestrator']} worker={ids['worker']}/{wires['worker']} session={ids['session']}/{wires['session']}"),
]
for p in d["preflights"]:
    detail = (f"cfg={p['configured_model_id']} wire={p['wire_model']} think={p['configured_thinking']} "
              f"wire_effort={p['wire_reasoning_effort']} http={p['http_status']} echoes={p['model_echoes']} "
              f"finish={p['finish_reasons']} reasoning_chars={p.get('reasoning_chars')} err={p['error']}")
    rows.append(("live_kimi_tui_setup", f"preflight_{p['wire_model']}", "pass" if p["ok"] else "fail", detail))
with open(sys.argv[2], "a", encoding="utf-8") as f:
    for r in rows:
        f.write("\t".join(r) + "\n")
PY

PROJ_DIR="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["proj_dir"])' "$E2E_ROOT/run_params.json")"
HOME_DIR="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["home_dir"])' "$E2E_ROOT/run_params.json")"
OS_HOME_DIR="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["os_home_dir"])' "$E2E_ROOT/run_params.json")"
OBJ="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["objective"])' "$E2E_ROOT/run_params.json")"
orch_model_cfg="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["orch_model"])' "$E2E_ROOT/run_params.json")"
worker_model_cfg="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["worker_model"])' "$E2E_ROOT/run_params.json")"
ORCH_THINK_CFG="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["orch_thinking"])' "$E2E_ROOT/run_params.json")"
WORKER_THINK_CFG="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["worker_thinking"])' "$E2E_ROOT/run_params.json")"
pass "live_kimi_tui_setup" "active_session_third_model_configured" "session model distinct from orchestrator and worker"

# --- Literal '/orchestrate :template:<id>' run via ptydrive (spec §13.4.1-4) --
# Runs the literal template command first; after the TUI renders the completion
# banner, opens the read-only /config -> Orchestrator -> Templates -> <id> detail
# view to assert rendered role/model/thinking rows on screen (zero writes; config
# is re-verified unchanged after exit), then Escapes back to the run transcript.
STEPS=()
exp() { STEPS+=(--expect "$1"); }
typ() { STEPS+=(--type "$1"); }
raw() { STEPS+=(--send-raw "$1"); }
CR=$'\r'
ESC=$'\x1b'

exp "Connected to"
typ "/orchestrate :template:$TEMPLATE_ID"; raw "$CR"
exp "Objective"
typ "$OBJ"; raw "$CR"
exp "orchestrator \\(${orch_model_cfg}\\) started"
exp "worker \\(${worker_model_cfg}\\) started"
exp "orchestration [^\n]* finished"
typ "/config"; raw "$CR"
exp "Settings:"
typ "Orchestrator"; raw "$CR"
exp "Orchestrator settings:"
typ "Templates"; raw "$CR"
exp "Orchestrator templates:"
typ "$TEMPLATE_ID"
exp "› (?:✓ )?$(python3 -c 'import re,sys; print(re.escape(sys.argv[1]))' "$TEMPLATE_ID")"
raw "$CR"
exp "Template ${TEMPLATE_ID}:"
exp "Role: orchestrator[^\n]{0,200}kimi-code/${orch_model_cfg}[^\n]{0,40}${ORCH_THINK_CFG}"
exp "Role: worker[^\n]{0,200}kimi-code/${worker_model_cfg}[^\n]{0,40}${WORKER_THINK_CFG}"
raw "$ESC"
exp "Orchestrator templates:"
raw "$ESC"
exp "Orchestrator settings:"
raw "$ESC"
exp "Settings:"
raw "$ESC"

PTYDRIVE_OK=0
if HOME="$OS_HOME_DIR" GOA_HOME="$HOME_DIR" "$PTYDRIVE" \
    --bin "$GOA_BIN" --dir "$PROJ_DIR" --log "$E2E_ROOT/pty.raw" \
    --wait-file "$PROJ_DIR/.goa/orchestrator/*/events.jsonl" \
    --wait-pattern '"type":"run_finished".*"ok":true' \
    --timeout "${LIVE_TUI_TIMEOUT:-480s}" --send-delay 400ms --settle 4s "${STEPS[@]}" \
    > "$E2E_ROOT/ptydrive.out" 2> "$E2E_ROOT/ptydrive.err"; then
  PTYDRIVE_OK=1
  pass "live_kimi_tui_run" "ptydrive_literal_template_run_completed" "ordered expects (start cards, run finished banner, role model/xhigh rows) and wait-pattern run_finished ok:true met"
else
  pt_tail="$(tail -c 900 "$E2E_ROOT/ptydrive.err" | tr '\n' ' ')"
  fail_soft "live_kimi_tui_run" "ptydrive_literal_template_run_completed" "ptydrive failed: $pt_tail"
fi

# Raw PTY capture retained at $E2E_ROOT/pty.raw; render stripped + VT screens.
set +e
python3 "$SCRIPT_DIR/live_kimi_common.py" assert-tui-rendered --root "$E2E_ROOT" \
    > "$E2E_ROOT/tui_rendered.out" 2> "$E2E_ROOT/tui_rendered.err"
python3 - "$E2E_ROOT/tui_rendered_checks.json" "$RESULTS_TSV" <<'PY'
import json, os, sys
p = sys.argv[1]
names = [
    "rendered_orchestrator_start_card_model",
    "rendered_worker_start_card_model",
    "vt_orchestrator_start_card",
    "vt_worker_start_card",
    "rendered_orchestrator_role_model_thinking",
    "rendered_worker_role_model_thinking",
    "vt_orchestrator_role_model_thinking",
    "vt_worker_role_model_thinking",
    "vt_footer_orchestrator_model_thinking",
    "vt_footer_worker_model_thinking",
    "rendered_active_session_model_not_a_role",
    "vt_active_session_model_in_status_bar",
]
if os.path.isfile(p):
    d = json.load(open(p))
else:
    d = {k: False for k in names}
checks = [(n, bool(d.get(n))) for n in names]
with open(sys.argv[2], "a", encoding="utf-8") as f:
    for name, ok in checks:
        f.write(f"live_kimi_tui_rendered\t{name}\t{'pass' if ok else 'fail'}\tom={d.get('orch_model')} wm={d.get('worker_model')} sm={d.get('session_model')} othink={d.get('orch_thinking')} wthink={d.get('worker_thinking')}\n")
    sys.exit(0 if all(ok for _, ok in checks) else 1)
PY
TRC=$?
set -e
if [ "$TRC" -ne 0 ]; then
  OVERALL_FAIL=1
fi

# Verify isolated home/project YAML role bindings and active session model were
# not mutated by the run or the read-only template detail view.
python3 - "$E2E_ROOT/run_params.json" "$RESULTS_TSV" <<'PY' || OVERALL_FAIL=1
import json, subprocess, sys
params = json.load(open(sys.argv[1]))
def ry(p):
    r = subprocess.run(["/usr/bin/ruby", "-ryaml", "-rjson", "-e", "print JSON.generate(YAML.load_file(ARGV[0]))", p], capture_output=True, text=True, check=True)
    return json.loads(r.stdout)
hy = ry(params["home_cfg_path"])
py = ry(params["proj_cfg_path"])
tmpl = ((hy.get("orchestrator") or {}).get("templates") or {}).get(params["template_id"]) or {}
roles = tmpl.get("roles") or {}
checks = [
    ("post_run_home_template_orchestrator_unchanged",
     roles.get("orchestrator", {}).get("model") == params["orch_model"]
     and roles.get("orchestrator", {}).get("provider") == params["provider_id"]
     and roles.get("orchestrator", {}).get("thinking_level") == params["orch_thinking"]),
    ("post_run_home_template_worker_unchanged",
     roles.get("worker", {}).get("model") == params["worker_model"]
     and roles.get("worker", {}).get("provider") == params["provider_id"]
     and roles.get("worker", {}).get("thinking_level") == params["worker_thinking"]),
    ("post_run_active_session_model_unchanged",
     hy.get("active_model") == params["session_model"] and py.get("active_model") == params["session_model"]),
]
with open(sys.argv[2], "a", encoding="utf-8") as f:
    for name, ok in checks:
        f.write(f"live_kimi_tui_config_isolation\t{name}\t{'pass' if ok else 'fail'}\tsm={hy.get('active_model')}\n")
    sys.exit(0 if all(ok for _, ok in checks) else 1)
PY

# Independent durable event verification + exact artifact byte comparison.
if python3 "$SCRIPT_DIR/live_kimi_common.py" verify --root "$E2E_ROOT" \
    > "$E2E_ROOT/verify_helper.out" 2> "$E2E_ROOT/verify_helper.err"; then
  python3 - "$E2E_ROOT/report.json" "$E2E_ROOT/evidence_summary.json" "$RESULTS_TSV" <<'PY'
import json, sys
r = json.load(open(sys.argv[1]))
e = json.load(open(sys.argv[2]))
rows = [
  ("run_finished_ok_true", f"run_id={r.get('run_id')} ok={r.get('run_finished_ok')}"),
  ("orchestrator_model_provider_xhigh", f"model={r['roles']['orchestrator']['model']} provider={r['roles']['orchestrator']['provider']} thinking={r['roles']['orchestrator']['thinking_level']} starts={r['agent_started_count'].get('orchestrator')}"),
  ("worker_model_provider_xhigh", f"model={r['roles']['worker']['model']} provider={r['roles']['worker']['provider']} thinking={r['roles']['worker']['thinking_level']} starts={r['agent_started_count'].get('worker')}"),
  ("resolved_config_complete_role_bindings", f"allowed_tools={e.get('resolved_allowed_tools')} config_source=template snapshot_version=1 topology=hub"),
  ("single_completed_delegate_to_worker", f"delegate_call_id={r.get('delegate_call_id')} count=1 result ok=True"),
  ("worker_finished_ok_and_write_succeeded", f"outcomes={r.get('agent_finished_outcomes')} tool_calls={r.get('complete_tool_calls')} results={r.get('tool_results')}"),
  ("artifact_exact_bytes_no_trailing_newline", f"len={r.get('artifact_bytes')} sha256={r.get('artifact_sha256')}"),
  ("no_agent_crashed_or_failed", f"outcomes={r.get('agent_finished_outcomes')}"),
  ("no_active_session_model_fallback", f"forbidden active session model absent from roles and agent_started"),
  ("orchestrator_made_no_file_mutating_tool_calls", f"orchestrator tools={e.get('tool_calls_by_role', {}).get('orchestrator')} synthesis_preview={e.get('orchestrator_synthesis_preview')}"),
]
with open(sys.argv[3], "a", encoding="utf-8") as f:
  for k, v in rows:
      f.write(f"live_kimi_tui_events_verify\t{k}\tpass\t{str(v)[:450]}\n")
PY
  pass "live_kimi_tui_events_verify" "verify_run_py_exit_zero" "all §13.3 assertions passed"
else
  v_err="$(tail -c 900 "$E2E_ROOT/verify_helper.err" | tr '\n' ' ')"
  fail_soft "live_kimi_tui_events_verify" "verify_run_py_exit_zero" "$v_err"
fi

if [ "$PTYDRIVE_OK" -ne 1 ]; then
  OVERALL_FAIL=1
fi

# Copy preflight + model diagnostics JSON already at $E2E_ROOT/diagnostics.json (§13.6).
if [ "$OVERALL_FAIL" -eq 0 ]; then
  echo "LIVE_KIMI_TUI_SCRIPT_PASS evidence=$E2E_ROOT"
  exit 0
fi
echo "LIVE_KIMI_TUI_SCRIPT_FAIL evidence=$E2E_ROOT (see results.tsv and failure_details.json)" >&2
exit 1
