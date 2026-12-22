#!/usr/bin/env bash
# Deterministic orchestration-template integration runner (native PTY + WebUI).
#
# Runs the two credential-free template suites against a loopback mock LLM with
# an aggressively scrubbed child environment (env -i allowlist — no *_API_KEY,
# *_TOKEN, *_SECRET, *_PASSWORD, or real provider variables can be inherited):
#   1. e2e/template_tui_mock.sh    — native PTY via e2e/ptydrive (24 assertions)
#   2. e2e/template_webui_mock.sh  — goa server + headless Chromium (agent-browser)
#
# Also runs the doc-syntax and config-semantics unit suites under the same
# scrubbed environment, then independently verifies evidence (loopback-only
# endpoints, dummy mock-key only, no credential patterns, all owned PIDs dead,
# all test ports free, no leftover agent-browser template sessions) and writes:
#   $OUT_DIR/results.tsv    — headerless suite<TAB>scenario<TAB>assertion<TAB>pass|fail<TAB>detail
#   $OUT_DIR/summary.json   — machine-readable summary and verification facts
#   $OUT_DIR/verification.json
#   $OUT_DIR/README.txt
#
# Exit status: 0 iff every assertion passes and all post-checks pass; else 1.
#
# Env overrides:
#   OUT_DIR  evidence directory
#            (default: <repo>/e2e/results/orchestration-templates-deterministic)
#   AGENT_BROWSER_BIN  path to agent-browser CLI (default: agent-browser in PATH)
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd -P)"
cd "$REPO_ROOT"

OUT_DIR="${OUT_DIR:-$REPO_ROOT/e2e/results/orchestration-templates-deterministic}"
mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd -P)"
case "$OUT_DIR" in
  "$REPO_ROOT"/e2e/results/*) ;;
  *)
    echo "Refusing OUT_DIR outside $REPO_ROOT/e2e/results: $OUT_DIR" >&2
    exit 2
    ;;
esac

for tool in go python3 ruby shasum; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "Missing required tool: $tool" >&2
    exit 2
  fi
done
AGENT_BROWSER_BIN="${AGENT_BROWSER_BIN:-agent-browser}"
if ! command -v "$AGENT_BROWSER_BIN" >/dev/null 2>&1; then
  if [ -x /opt/homebrew/bin/agent-browser ]; then
    AGENT_BROWSER_BIN=/opt/homebrew/bin/agent-browser
  else
    echo "Missing required tool: agent-browser" >&2
    exit 2
  fi
fi
AGENT_BROWSER_BIN="$(cd "$(dirname "$(command -v "$AGENT_BROWSER_BIN")")" && pwd -P)/$(basename "$(command -v "$AGENT_BROWSER_BIN")")"

# Clean only the known sub-suite output directories inside the verified OUT_DIR.
rm -rf "$OUT_DIR/tui" "$OUT_DIR/webui"
rm -f "$OUT_DIR/results.tsv" "$OUT_DIR/summary.json" "$OUT_DIR/verification.json" \
  "$OUT_DIR/README.txt" "$OUT_DIR/env_audit.json" "$OUT_DIR/unit_tests.log" \
  "$OUT_DIR/tui.stdout.log" "$OUT_DIR/webui.stdout.log"

STARTED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
SECONDS=0
GIT_HEAD="$(git rev-parse HEAD 2>/dev/null || echo unknown)"
REAL_HOME="${HOME:-/Users/$(id -un)}"
USER_CFG="$REAL_HOME/.goa/config.yaml"
USER_CFG_SHA_BEFORE="ABSENT"
if [ -f "$USER_CFG" ]; then
  USER_CFG_SHA_BEFORE="$(shasum -a 256 "$USER_CFG" | awk '{print $1}')"
fi

# Go caches are resolved before scrubbing so offline builds never redownload modules.
GOCACHE_VAL="$(go env GOCACHE)"
GOMODCACHE_VAL="$(go env GOMODCACHE)"
GOPATH_VAL="$(go env GOPATH)"

# Keep TMPDIR and the agent-browser socket dir SHORT: macOS Unix socket sun_path
# is limited to 103 bytes, and agent-browser places <session>.sock directly in
# AGENT_BROWSER_SOCKET_DIR. Isolating AB_SOCK_DIR also isolates agent-browser
# daemons (which otherwise idle up to 1h after `close`) so we can stop them all.
SHORT_TMP="$(mktemp -d /tmp/goa-e2e.XXXXXX)"
AB_SOCK_DIR="$SHORT_TMP/ab-sock"
RUN_TMP="$SHORT_TMP/run"
CLEAN_HOME="$SHORT_TMP/home"
mkdir -p "$AB_SOCK_DIR" "$CLEAN_HOME" "$RUN_TMP/bin" "$SHORT_TMP/tmp"
chmod 700 "$AB_SOCK_DIR"

stop_ab_daemons() {
  python3 - "$AB_SOCK_DIR" <<'PY'
import os, signal, subprocess, sys, time

sock_dir = sys.argv[1]
target = "AGENT_BROWSER_" + "SOCKET_DIR=" + sock_dir
out = subprocess.check_output(["ps", "eww", "-ax", "-o", "pid=,args="], text=True, errors="replace")

ppid_out = subprocess.check_output(["ps", "-eo", "pid=,ppid="], text=True)
ppid_of = {}
for ln in ppid_out.splitlines():
    p = ln.split()
    if len(p) == 2 and p[0].isdigit() and p[1].isdigit():
        ppid_of[int(p[0])] = int(p[1])
ancestors = set()
cur = os.getpid()
while cur and cur not in ancestors:
    ancestors.add(cur)
    cur = ppid_of.get(cur, 0)

def alive(pid):
    r = subprocess.run(["ps", "-p", str(pid), "-o", "stat="], capture_output=True, text=True)
    st = r.stdout.strip()
    return bool(st) and not st.startswith("Z")

victims = []
for ln in out.splitlines():
    ln = ln.strip()
    if not ln:
        continue
    parts = ln.split()
    if not parts[0].isdigit() or int(parts[0]) in ancestors:
        continue
    if target in parts[1:]:
        victims.append(int(parts[0]))

for pid in victims:
    try:
        os.kill(pid, signal.SIGTERM)
    except ProcessLookupError:
        pass
deadline = time.time() + 2.0
remaining = [p for p in victims if alive(p)]
while remaining and time.time() < deadline:
    time.sleep(0.1)
    remaining = [p for p in victims if alive(p)]
for pid in remaining:
    try:
        os.kill(pid, signal.SIGKILL)
    except ProcessLookupError:
        pass
time.sleep(0.2)
for pid in victims:
    if not alive(pid):
        print(pid)
PY
}

cleanup_tmp() {
  stop_ab_daemons >/dev/null 2>&1 || true
  if [ -n "${SHORT_TMP:-}" ] && [ -d "$SHORT_TMP" ]; then
    rm -rf "$SHORT_TMP"
  fi
}
trap cleanup_tmp EXIT

echo "Building goa and ptydrive once into isolated temp dir (GOPROXY=off)..."
(cd "$REPO_ROOT" && GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go build -o "$RUN_TMP/bin/goa" ./cmd/goa)
(cd "$REPO_ROOT/e2e/ptydrive" && GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go build -o "$RUN_TMP/bin/ptydrive" .)

# Strict allowlist for child environment: nothing from the ambient credential
# environment (API keys, tokens, SSH agent socket, proxies, GOA_* overrides) survives.
SCRUB_ENV=(
  "PATH=$PATH"
  "TMPDIR=$SHORT_TMP/tmp"
  "HOME=$CLEAN_HOME"
  "USER=$(id -un)"
  "LOGNAME=$(id -un)"
  "TERM=xterm-256color"
  "LANG=${LANG:-en_US.UTF-8}"
  "GOCACHE=$GOCACHE_VAL"
  "GOMODCACHE=$GOMODCACHE_VAL"
  "GOPATH=$GOPATH_VAL"
  "GOPROXY=off"
  "GOSUMDB=off"
  "GOTOOLCHAIN=local"
  "GOFLAGS=-mod=readonly"
  "GIT_AUTHOR_NAME=Goa E2E"
  "GIT_AUTHOR_EMAIL=e2e@localhost"
  "GIT_COMMITTER_NAME=Goa E2E"
  "GIT_COMMITTER_EMAIL=e2e@localhost"
  "NO_PROXY=127.0.0.1,localhost"
  "no_proxy=127.0.0.1,localhost"
  "AGENT_BROWSER_SOCKET_DIR=$AB_SOCK_DIR"
)
if [ -n "${LC_ALL:-}" ]; then
  SCRUB_ENV+=("LC_ALL=$LC_ALL")
fi

# Record the actual environment seen inside an env -i child (names only, never values).
env -i "${SCRUB_ENV[@]}" python3 -c '
import json, os, re
names = sorted(os.environ)
sensitive = sorted(
    k for k in names
    if re.search(r"(^|_)(API_?KEY|KEY|TOKEN|SECRET|PASSWORD|CREDENTIAL|AUTH|COOKIE)(_|$)", k, re.I)
)
print(json.dumps({"scrubbed": True, "sensitive_env_names": sensitive, "env_names": names}, indent=2))
' > "$OUT_DIR/env_audit.json"

echo "Running orchestrator doc-syntax and config-semantics unit tests (scrubbed env)..."
UNIT_RC=0
set +e
(cd "$REPO_ROOT" && env -i "${SCRUB_ENV[@]}" go test -count=1 -timeout 60s \
  ./config ./core/commands ./core/commands/help) > "$OUT_DIR/unit_tests.log" 2>&1
UNIT_RC=$?
set -e
echo "Unit tests exit code: $UNIT_RC (log: $OUT_DIR/unit_tests.log)"

echo "Running native PTY TUI template suite..."
TUI_RC=0
set +e
env -i "${SCRUB_ENV[@]}" \
  E2E_ROOT="$OUT_DIR/tui" \
  GOA_BIN="$RUN_TMP/bin/goa" \
  PTYDRIVE="$RUN_TMP/bin/ptydrive" \
  SKIP_BUILD=1 \
  bash "$SCRIPT_DIR/template_tui_mock.sh" > "$OUT_DIR/tui.stdout.log" 2>&1
TUI_RC=$?
set -e
echo "TUI suite exit code: $TUI_RC (log: $OUT_DIR/tui.stdout.log)"

echo "Running headless WebUI template suite..."
WEBUI_RC=0
set +e
env -i "${SCRUB_ENV[@]}" \
  E2E_ROOT="$OUT_DIR/webui" \
  GOA_BIN="$RUN_TMP/bin/goa" \
  AGENT_BROWSER_BIN="$AGENT_BROWSER_BIN" \
  bash "$SCRIPT_DIR/template_webui_mock.sh" > "$OUT_DIR/webui.stdout.log" 2>&1
WEBUI_RC=$?
set -e
echo "WebUI suite exit code: $WEBUI_RC (log: $OUT_DIR/webui.stdout.log)"

# agent-browser close closes Chrome, but the daemon can stay idle up to 1h.
# Stop every daemon started under our dedicated AGENT_BROWSER_SOCKET_DIR.
stop_ab_daemons | sort -u > "$OUT_DIR/daemon_pids.txt"
echo "Owned agent-browser daemons stopped: $(wc -l < "$OUT_DIR/daemon_pids.txt" | tr -d ' ') (pids in daemon_pids.txt)"

USER_CFG_SHA_AFTER="ABSENT"
if [ -f "$USER_CFG" ]; then
  USER_CFG_SHA_AFTER="$(shasum -a 256 "$USER_CFG" | awk '{print $1}')"
fi
USER_UNCHANGED="0"
if [ "$USER_CFG_SHA_BEFORE" = "$USER_CFG_SHA_AFTER" ]; then
  USER_UNCHANGED="1"
fi

GOA_SHA="$(shasum -a 256 "$RUN_TMP/bin/goa" | awk '{print $1}')"
DURATION_SEC="$SECONDS"

set +e
python3 "$SCRIPT_DIR/orchestration_templates_evidence.py" \
  --out-dir "$OUT_DIR" \
  --tui-rc "$TUI_RC" --webui-rc "$WEBUI_RC" --unit-rc "$UNIT_RC" \
  --user-config-unchanged "$USER_UNCHANGED" \
  --env-audit "$OUT_DIR/env_audit.json" \
  --real-home "$REAL_HOME" \
  --clean-home "$CLEAN_HOME" \
  --sock-dir "$AB_SOCK_DIR" \
  --run-tmp "$RUN_TMP" \
  --goa-bin "$RUN_TMP/bin/goa" \
  --ptydrive "$RUN_TMP/bin/ptydrive" \
  --git-head "$GIT_HEAD" --goa-sha256 "$GOA_SHA" \
  --started-at "$STARTED_AT" --duration-sec "$DURATION_SEC"
VERIFY_RC=$?
set -e

echo "Combined results: $OUT_DIR/results.tsv"
echo "Summary:          $OUT_DIR/summary.json"
if [ "$VERIFY_RC" -ne 0 ]; then
  echo "Deterministic orchestration-template integration FAILED (verify_rc=$VERIFY_RC)" >&2
  exit "$VERIFY_RC"
fi
echo "ALL DETERMINISTIC ORCHESTRATION-TEMPLATE CHECKS PASSED"
exit 0
