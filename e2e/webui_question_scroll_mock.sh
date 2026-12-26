#!/usr/bin/env bash
# webui_question_scroll_mock.sh — deterministic e2e for scrolling through
# conversation history while a question / input-capturing overlay is open.
#
# Surfaces and planes covered (loopback mock LLM, headless Chromium only):
#   1. WebUI blocks plane (browser default): `ask_user_question` WITH options
#      (ClarifyCard option selector overlay) — history visible above full-cell
#      #grid, real wheel up reaches early history lines and stays parked across
#      live selector/filter frames, real wheel back to bottom re-arms and shows
#      the option selector on screen, answering restores normal scrolling.
#   2. WebUI blocks plane: `ask_user_question` WITHOUT options (free-text main
#      input line) — scrollable while question is open and after answering.
#   3. WebUI blocks plane: `/orchestrate` picker (`SelectOption` capturing
#      overlay) — scrollable while overlay is open, Escape closes cleanly.
#   4. WebUI cells plane (`--server-cells`): option question overlay — wheel up
#      through scrollback works and view stays parked.
#   5. TUI (ptydrive PTY): `ask_user_question` options render, early history
#      lines reach the terminal stream for native scrollback, option answer
#      drives the follow-up model turn.
#
# Hermetic: isolated HOME=GOA_HOME root with .goa/config.yaml (no first-run
# wizard, no real ~/.goa writes), loopback-only mock LLM, no LM Studio port 1234,
# dedicated short AGENT_BROWSER_SOCKET_DIR, kills only its own PIDs/daemons.
#
# Usage:
#   GOA_BIN=/path/to/goa PTYDRIVE=/path/to/ptydrive bash e2e/webui_question_scroll_mock.sh
#   E2E_ROOT=/tmp/my-wqs bash e2e/webui_question_scroll_mock.sh  # builds binaries

set -euo pipefail
cd "$(dirname "$0")/.."
REPO_ROOT="$PWD"

E2E_ROOT="${E2E_ROOT:-/tmp/goa-e2e/wqs-$(date +%Y%m%d-%H%M%S)}"
mkdir -p "$E2E_ROOT"
E2E_ROOT="$(cd "$E2E_ROOT" && pwd -P)"
if [ -n "$(ls -A "$E2E_ROOT" 2>/dev/null)" ]; then
  echo "FAIL: E2E_ROOT ($E2E_ROOT) is not empty — refusing stale artifacts" >&2
  exit 2
fi
export E2E_ROOT

USER_GOA_BIN="${GOA_BIN:-}"
USER_PTYDRIVE="${PTYDRIVE:-}"
if [ -z "$USER_GOA_BIN" ]; then
  mkdir -p "$E2E_ROOT/build"
  GOA_BIN="$E2E_ROOT/build/goa"
  (cd "$REPO_ROOT" && go build -o "$GOA_BIN" ./cmd/goa)
  export GOA_BIN
fi
if [ -z "$USER_PTYDRIVE" ]; then
  mkdir -p "$E2E_ROOT/build"
  PTYDRIVE="$E2E_ROOT/build/ptydrive"
  (cd "$REPO_ROOT" && go build -o "$PTYDRIVE" ./e2e/ptydrive)
  export PTYDRIVE
fi
CDP_PREP="$E2E_ROOT/cdp_prep"
(cd "$REPO_ROOT" && go build -o "$CDP_PREP" ./e2e/cdp_prep)
export CDP_PREP_BIN="$CDP_PREP"

export AGENT_BROWSER_BIN="${AGENT_BROWSER_BIN:-/opt/homebrew/bin/agent-browser}"
if [ ! -x "$AGENT_BROWSER_BIN" ]; then
  AGENT_BROWSER_BIN="$(command -v agent-browser)"
  export AGENT_BROWSER_BIN
fi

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
import socket, sys, time
port = int(sys.argv[1])
# SO_REUSEADDR matches Go net.Listen's bind semantics (ignores TIME_WAIT residue).
# Also confirm nothing answers a TCP connect on the port.
free = False
for _ in range(20):
    s = socket.socket()
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    try:
        s.bind(("127.0.0.1", port))
        bound = True
    except OSError:
        bound = False
    finally:
        s.close()
    c = socket.socket()
    c.settimeout(0.2)
    listening = c.connect_ex(("127.0.0.1", port)) == 0
    c.close()
    if bound and not listening:
        free = True
        break
    time.sleep(0.15)
print("yes" if free else "no")
PY
}

MOCK_PORT="$(free_port)"
WEB_PORT="$(free_port)"
WEB_CELLS_PORT="$(free_port)"
while [ "$WEB_PORT" = "$MOCK_PORT" ] || [ "$WEB_CELLS_PORT" = "$MOCK_PORT" ] || [ "$WEB_CELLS_PORT" = "$WEB_PORT" ]; do
  WEB_PORT="$(free_port)"
  WEB_CELLS_PORT="$(free_port)"
done
export MOCK_PORT WEB_PORT WEB_CELLS_PORT

HOME_DIR="$E2E_ROOT/home"
TMP_DIR="$E2E_ROOT/tmp"
PROJ_BLOCKS="$E2E_ROOT/proj_blocks"
PROJ_CELLS="$E2E_ROOT/proj_cells"
PROJ_TUI="$E2E_ROOT/proj_tui"
mkdir -p "$HOME_DIR/.goa" "$TMP_DIR" "$PROJ_BLOCKS/.goa" "$PROJ_CELLS/.goa" "$PROJ_TUI/.goa"
export HOME="$HOME_DIR" GOA_HOME="$HOME_DIR" TMPDIR="$TMP_DIR"
export GOCACHE="${GOCACHE:-$(go env GOCACHE)}" GOMODCACHE="${GOMODCACHE:-$(go env GOMODCACHE)}" GOPATH="${GOPATH:-$(go env GOPATH)}"

AB_SOCK_DIR="/tmp/gabs-wqs-$$"
mkdir -p "$AB_SOCK_DIR"
export AGENT_BROWSER_SOCKET_DIR="$AB_SOCK_DIR"
export AGENT_BROWSER_SESSION="goa-wqs-$$"

python3 - <<'PY'
import hashlib
import json
import os

root = os.environ["E2E_ROOT"]
home = os.path.join(root, "home")
mock_port = int(os.environ["MOCK_PORT"])

home_cfg = {
    "active_provider": "mock",
    "active_model": "mock-chat",
    "providers": [{"id": "mock", "name": "Mock", "endpoint": "http://127.0.0.1:%d/v1" % mock_port,
                   "api_key": "mock-key", "preferred": True}],
    "models": [{"id": "mock-chat", "provider": "mock", "model": "mock-chat", "thinking_level": "off"}],
    "memory": {"enabled": False},
    "telegram": {"enabled": False},
    "thinking_levels": {"default": "off", "main_agent": "off"},
}
proj_cfg = dict(home_cfg)
proj_cfg.update({
    "execution": {"mode": "yolo"},
    "mode": {"defaults": {"coder": "yolo"}},
    "tools": {"enabled": {"ask_user_question": True}},
})
with open(os.path.join(home, ".goa", "config.yaml"), "w") as f:
    json.dump(home_cfg, f, indent=2)
for sub in ("proj_blocks", "proj_cells", "proj_tui"):
    with open(os.path.join(root, sub, ".goa", "config.yaml"), "w") as f:
        json.dump(proj_cfg, f, indent=2)


def lines(prefix, n):
    out = []
    for i in range(1, n + 1):
        h = hashlib.md5(("%s-%d" % (prefix, i)).encode()).hexdigest()[:12]
        out.append("%s_%03d hash-%s token-%d-%s" % (prefix, i, h, i * 37, h[::-1][:6]))
    return "\n".join(out)


OPT_Q = "Which branch should we target for the release?"
OPT_OPTS = ["opt_alpha_main", "opt_beta_release", "opt_gamma_dev"]
FREE_Q = "Type a free-form note for the release plan?"

M_HIST = "WQS_HISTORY_MARKER"
M_OPT = "WQS_OPT_MARKER"
M_FREE = "WQS_FREE_MARKER"
C_HIST = "WQS_CHIST_MARKER"
C_OPT = "WQS_COPT_MARKER"
T_HIST = "WQS_TUI_HIST_MARKER"
T_OPT = "WQS_TUI_OPT_MARKER"

rules = [
    {"match": M_HIST, "not_match": [M_OPT, M_FREE], "reply": lines("WQS_HIST", 150), "chunk": 16},
    {"match": M_OPT, "not_match": [M_FREE], "tool_once": True,
     "tool": {"name": "ask_user_question", "args": {"questions": [{"question": OPT_Q, "options": OPT_OPTS}]}}},
    {"match": M_OPT, "not_match": [M_FREE], "reply": "WQS_OPT_ANSWER_OK branch confirmed"},
    {"match": M_FREE, "tool_once": True,
     "tool": {"name": "ask_user_question", "args": {"questions": [{"question": FREE_Q}]}}},
    {"match": M_FREE, "reply": "WQS_FREE_ANSWER_OK note recorded"},
    {"match": C_HIST, "not_match": [C_OPT], "reply": lines("WQS_CHIST", 120), "chunk": 16},
    {"match": C_OPT, "tool_once": True,
     "tool": {"name": "ask_user_question",
              "args": {"questions": [{"question": "Choose a cell-plane option?", "options": ["cell_opt_one", "cell_opt_two"]}]}}},
    {"match": C_OPT, "reply": "WQS_COPT_DONE"},
    {"match": T_HIST, "not_match": [T_OPT], "reply": lines("WQS_TUI_HIST", 90), "chunk": 16},
    {"match": T_OPT, "tool_once": True,
     "tool": {"name": "ask_user_question",
              "args": {"questions": [{"question": "Which release channel for TUI?", "options": ["tui_opt_alpha", "tui_opt_beta", "tui_opt_gamma"]}]}}},
    {"match": T_OPT, "reply": "WQS_TUI_OPT_ANSWER_OK"},
]
with open(os.path.join(root, "mock_script.json"), "w") as f:
    json.dump({"rules": rules}, f, indent=2)
PY

MOCK_PID=""
WEB_PID=""
WEB_CELLS_PID=""

cleanup() {
  local rc=$?
  trap - EXIT INT TERM
  set +e
  local report="$E2E_ROOT/cleanup.txt"
  : > "$report"
  local cleanup_failed=0

  # Stop owned agent-browser session and verify its headless Chrome root exited.
  local chrome_pid="" udd="" ws_out="" cdp_port=""
  ws_out="$(AGENT_BROWSER_SESSION="$AGENT_BROWSER_SESSION" "$AGENT_BROWSER_BIN" get cdp-url 2>/dev/null || true)"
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
  AGENT_BROWSER_SESSION="$AGENT_BROWSER_SESSION" "$AGENT_BROWSER_BIN" close >/dev/null 2>&1 || true
  sleep 1
  if [ -n "$chrome_pid" ] && ps -p "$chrome_pid" >/dev/null 2>&1; then
    local still_args
    still_args="$(ps -p "$chrome_pid" -o args= 2>/dev/null || true)"
    if [ -n "$udd" ] && [[ "$still_args" == *"$udd"* ]] && [[ "$still_args" == *"--headless"* ]]; then
      kill -9 "$chrome_pid" 2>/dev/null || true
      sleep 0.5
    fi
  fi
  if [ -z "$chrome_pid" ] || ! ps -p "$chrome_pid" >/dev/null 2>&1; then
    echo "chrome_root_stopped PASS pid=${chrome_pid:-none}" >> "$report"
  else
    echo "chrome_root_stopped FAIL pid=$chrome_pid" >> "$report"
    cleanup_failed=1
  fi

  # Stop agent-browser daemons bound ONLY to our AGENT_BROWSER_SOCKET_DIR.
  if ! python3 - "$AB_SOCK_DIR" >> "$report" <<'PY'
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
        if len(parts) < 3 or not parts[0].isdigit():
            continue
        pid = int(parts[0])
        if pid in fam:
            continue
        argv0 = os.path.basename(parts[1])
        if "agent-browser" not in argv0 and "/agent-browser/" not in parts[2]:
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
left = victims()
print("daemons_stopped remaining=" + repr(left))
sys.exit(0 if not left else 1)
PY
  then
    cleanup_failed=1
  fi

  # Stop owned goa servers (ignore SIGINT/SIGTERM -> SIGKILL own verified PIDs).
  local spid
  for spid in "$WEB_PID" "$WEB_CELLS_PID"; do
    if [ -n "$spid" ]; then
      kill "$spid" 2>/dev/null || true
      sleep 0.5
      kill -9 "$spid" 2>/dev/null || true
      wait "$spid" 2>/dev/null || true
      if ps -p "$spid" >/dev/null 2>&1; then
        echo "server_stopped FAIL pid=$spid" >> "$report"
        cleanup_failed=1
      else
        echo "server_stopped PASS pid=$spid" >> "$report"
      fi
    fi
  done

  if [ -n "$MOCK_PID" ]; then
    kill "$MOCK_PID" 2>/dev/null || true
    wait "$MOCK_PID" 2>/dev/null || true
  fi
  local p
  for p in "$MOCK_PORT" "$WEB_PORT" "$WEB_CELLS_PORT"; do
    if [ "$(port_free "$p")" = "yes" ]; then
      echo "port_free PASS port=$p" >> "$report"
    else
      echo "port_free FAIL port=$p" >> "$report"
      cleanup_failed=1
    fi
  done

  python3 - "$AB_SOCK_DIR" <<'PY'
import os, shutil, sys
p = sys.argv[1]
if p.startswith("/tmp/gabs-wqs-") and os.path.isdir(p):
    shutil.rmtree(p, ignore_errors=True)
PY
  echo "cleanup original_rc=$rc cleanup_failed=$cleanup_failed" >> "$report"
  if [ "$rc" -ne 0 ]; then exit "$rc"; fi
  if [ "$cleanup_failed" -ne 0 ]; then exit 1; fi
  exit 0
}
trap cleanup EXIT INT TERM

# ---------------------------------------------------------------- services

MOCK_LLM_PORT="$MOCK_PORT" MOCK_MODEL_ID="mock-chat" MOCK_SCRIPT="$E2E_ROOT/mock_script.json" \
  MOCK_STREAM_CHUNK_DELAY_MS=5 MOCK_LLM_LOG="$E2E_ROOT/mock_requests.log" \
  python3 "$REPO_ROOT/e2e/mockllm/server.py" > "$E2E_ROOT/mock_server.out" 2>&1 &
MOCK_PID=$!
for _ in $(seq 1 50); do
  curl -s --max-time 1 "http://127.0.0.1:$MOCK_PORT/v1/models" >/dev/null 2>&1 && break
  sleep 0.2
done
curl -s --max-time 2 "http://127.0.0.1:$MOCK_PORT/v1/models" >/dev/null 2>&1 \
  || { echo "FAIL: mock LLM did not become ready" >&2; exit 1; }

(
  cd "$PROJ_BLOCKS"
  GOA_ACTIVE_PROVIDER=mock GOA_ACTIVE_MODEL=mock-chat \
    exec "$GOA_BIN" server --server-addr "127.0.0.1:$WEB_PORT"
) > "$E2E_ROOT/web_blocks.log" 2>&1 &
WEB_PID=$!

(
  cd "$PROJ_CELLS"
  GOA_ACTIVE_PROVIDER=mock GOA_ACTIVE_MODEL=mock-chat \
    exec "$GOA_BIN" server --server-cells --server-addr "127.0.0.1:$WEB_CELLS_PORT"
) > "$E2E_ROOT/web_cells.log" 2>&1 &
WEB_CELLS_PID=$!

for port in "$WEB_PORT" "$WEB_CELLS_PORT"; do
  ok=0
  for _ in $(seq 1 60); do
    if curl -s -o /dev/null "http://127.0.0.1:$port/" 2>/dev/null; then ok=1; break; fi
    sleep 0.5
  done
  [ "$ok" = "1" ] || { echo "FAIL: goa server on port $port did not become ready" >&2; exit 1; }
done

# ---------------------------------------------------------------- WebUI legs

rc_webui=0
if python3 - <<'PY' > "$E2E_ROOT/webui_driver.out" 2>&1
import re
import sys
import time
import urllib.error
import urllib.request

import os

root = os.environ["E2E_ROOT"]
sys.path.insert(0, os.getcwd() + "/e2e")
from webui_driver import WebUIDriver

ab_bin = os.environ["AGENT_BROWSER_BIN"]
session = os.environ["AGENT_BROWSER_SESSION"]
cdp_prep = os.environ["CDP_PREP_BIN"]
blocks_port = os.environ["WEB_PORT"]
cells_port = os.environ["WEB_CELLS_PORT"]

d = WebUIDriver(ab_bin, session, root, cdp_prep_bin=cdp_prep)
results_path = os.path.join(root, "results.tsv")
with open(results_path, "w", encoding="utf-8") as f:
    f.write("scenario\tassertion\tstatus\tdetail\n")
checks = []


def check(scenario, name, cond, detail=""):
    status = "PASS" if cond else "FAIL"
    with open(results_path, "a", encoding="utf-8") as f:
        clean = re.sub(r"\s+", " ", str(detail)).strip()[:400]
        f.write(f"{scenario}\t{name}\t{status}\t{clean}\n")
    print(f"{status} [{scenario}] {name} :: {str(detail)[:220]}", flush=True)
    checks.append((scenario, name, bool(cond)))


def session_url(port):
    class NoRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, req, fp, code, msg, headers, newurl):
            return None

    opener = urllib.request.build_opener(NoRedirect)
    for _ in range(40):
        try:
            r = opener.open(f"http://127.0.0.1:{port}/", timeout=1)
            loc = r.headers.get("Location") or ""
        except urllib.error.HTTPError as e:
            loc = e.headers.get("Location") or ""
        except Exception:
            loc = ""
        if loc:
            return loc if loc.startswith("http") else f"http://127.0.0.1:{port}{loc}"
        time.sleep(0.25)
    raise RuntimeError(f"no redirect URL on port {port}")


def metrics():
    return d.eval_js(r"""(function(){
      var s = document.getElementById('screen');
      var b = document.getElementById('blocks');
      var sb = document.getElementById('scrollback');
      var g = document.getElementById('grid');
      var sr = s.getBoundingClientRect();
      var vr = [];
      for (var i = 0; i < b.children.length; i++) {
        var r = b.children[i].getBoundingClientRect();
        if (r.bottom > sr.top + 2 && r.top < sr.bottom - 2 && r.height > 0) {
          vr.push(b.children[i].innerText || b.children[i].textContent || '');
        }
      }
      var vg = [];
      var rows = document.getElementById('rows');
      for (var j = 0; j < rows.children.length; j++) {
        var rr = rows.children[j].getBoundingClientRect();
        if (rr.bottom > sr.top + 2 && rr.top < sr.bottom - 2) {
          vg.push(rows.children[j].textContent || '');
        }
      }
      var blocksHits = 0, samples = 0;
      for (var y = sr.top + 24; y < sr.bottom - 16; y += 40) {
        samples++;
        var hit = document.elementFromPoint(sr.left + 40, y);
        if (hit && b.contains(hit)) blocksHits++;
      }
      return {
        scrollTop: s.scrollTop, scrollHeight: s.scrollHeight, clientHeight: s.clientHeight,
        maxScroll: s.scrollHeight - s.clientHeight,
        blocksHits: blocksHits, hitSamples: samples,
        blocksDisplay: getComputedStyle(b).display, blocksH: b.getBoundingClientRect().height,
        visibleBlocks: vr.join('\n'), visibleGrid: vg.join('\n'),
        sbChildren: sb ? sb.children.length : 0, sbHidden: sb ? sb.hidden : true,
        gridH: g.getBoundingClientRect().height,
        overlay: s.classList.contains('overlay-mode'),
        plane: document.body.dataset.plane || ''
      };
    })()""")


def wheel(dy, times=3):
    d.ab(["mouse", "move", "500", "240"])
    for _ in range(times):
        d.ab(["mouse", "wheel", str(dy)])
        time.sleep(0.12)
    time.sleep(0.45)


def wheel_to_bottom():
    m = metrics()
    for _ in range(10):
        if m["maxScroll"] - m["scrollTop"] <= 24:
            return m
        wheel(1500, times=2)
        m = metrics()
    return m


def send_prompt(text):
    d.focus_grid()
    d.submit_command(text)


def wait_js(expr, timeout=25):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            if d.eval_js(expr):
                return True
        except Exception:
            pass
        time.sleep(0.25)
    return False


def open_plane(port, expected_plane):
    url = session_url(port)
    d.ab(["open", url])
    d.ab(["set", "viewport", "1000", "560"])
    d.bring_to_front(url, permissions="")
    ok = wait_js(
        "document.body && document.body.dataset.plane==='%s' && document.getElementById('status') && "
        "document.getElementById('status').dataset.state==='live'" % expected_plane, 30)
    st = d.page_state()
    check(expected_plane + "_attach", "live_plane", ok and st.get("plane") == expected_plane,
          {"expected": expected_plane, "plane": st.get("plane"), "live": ok})


open_plane(blocks_port, "blocks")
send_prompt("WQS_HISTORY_MARKER fill long history")
ok_hist = wait_js("document.getElementById('blocks').innerText.indexOf('WQS_HIST_150') >= 0", 30)
time.sleep(0.8)
m_b0 = metrics()
check("blocks_history", "overflows_at_bottom", ok_hist and m_b0["maxScroll"] > 500 and m_b0["maxScroll"] - m_b0["scrollTop"] <= 24,
      m_b0)

wheel(-600, times=2)
m_b_up = metrics()
time.sleep(0.8)
m_b_park = metrics()
check("blocks_history", "baseline_wheel_up_parks",
      m_b_up["scrollTop"] < m_b0["scrollTop"] - 200 and abs(m_b_park["scrollTop"] - m_b_up["scrollTop"]) < 5,
      {"bottom": m_b0["scrollTop"], "up": m_b_up["scrollTop"], "park": m_b_park["scrollTop"]})
m_b_bot = wheel_to_bottom()
check("blocks_history", "wheel_to_bottom_rearms", m_b_bot["maxScroll"] - m_b_bot["scrollTop"] <= 24, m_b_bot["scrollTop"])

# --- Option question (ask_user_question with options -> capturing selector overlay)
send_prompt("WQS_OPT_MARKER ask options")
ok_opt = wait_js("(function(){var s=document.getElementById('screen');var g=document.getElementById('grid').innerText||'';return s.classList.contains('overlay-mode') && g.indexOf('Which branch should we target for the release?')>=0 && g.indexOf('opt_gamma_dev')>=0;})()", 30)
time.sleep(0.6)
m_o0 = metrics()
d.screenshot("blocks_option_question_bottom", check=False)
check("blocks_option_q", "overlay_open_and_options_visible_at_bottom",
      ok_opt and m_o0["overlay"] and m_o0["blocksDisplay"] != "none" and m_o0["maxScroll"] > 500
      and m_o0["maxScroll"] - m_o0["scrollTop"] <= 24
      and "opt_alpha_main" in m_o0["visibleGrid"] and "opt_gamma_dev" in m_o0["visibleGrid"],
      m_o0)

wheel(-700, times=3)
m_ou = metrics()
time.sleep(0.8)
m_ou_park = metrics()
d.screenshot("blocks_option_question_scrolled_up", check=False)
check("blocks_option_q", "wheel_up_reveals_early_history",
      m_ou["scrollTop"] < m_o0["scrollTop"] - 200 and m_ou["blocksHits"] >= 6
      and re.search(r"WQS_HIST_0[0-5]\d\b", m_ou["visibleBlocks"]) is not None,
      {"before": m_o0["scrollTop"], "after": m_ou["scrollTop"], "blocksHits": m_ou["blocksHits"],
       "hitSamples": m_ou["hitSamples"], "visible_sample": m_ou["visibleBlocks"][:200]})

d.press_key("ArrowDown")
d.press_key("ArrowUp")
d.type_text("beta")
time.sleep(1.2)
m_ou_live = metrics()
check("blocks_option_q", "stays_parked_across_live_overlay_frames",
      m_ou_live["overlay"] and abs(m_ou_live["scrollTop"] - m_ou_park["scrollTop"]) < 5,
      {"park": m_ou_park["scrollTop"], "after_live_frames": m_ou_live["scrollTop"], "overlay": m_ou_live["overlay"]})

m_oback = wheel_to_bottom()
check("blocks_option_q", "wheel_back_to_bottom_shows_filtered_option",
      m_oback["maxScroll"] - m_oback["scrollTop"] <= 24 and "opt_beta_release" in m_oback["visibleGrid"],
      {"top": m_oback["scrollTop"], "max": m_oback["maxScroll"], "visibleGrid": m_oback["visibleGrid"][-300:]})

d.press_key("Enter")
ok_ans = wait_js("document.getElementById('blocks').innerText.indexOf('WQS_OPT_ANSWER_OK') >= 0 && !document.getElementById('screen').classList.contains('overlay-mode')", 30)
time.sleep(0.6)
m_ab = metrics()
wheel(-800, times=2)
m_au = metrics()
check("blocks_option_q", "scroll_works_after_answering",
      ok_ans and not m_ab["overlay"] and m_au["scrollTop"] < m_ab["scrollTop"] - 200,
      {"answered": ok_ans, "bottom": m_ab["scrollTop"], "after_wheel": m_au["scrollTop"]})
wheel_to_bottom()

# --- Free-text question (no options -> main input line clarify)
send_prompt("WQS_FREE_MARKER ask free text")
ok_fq = wait_js("(function(){var b=document.getElementById('blocks').innerText||'';var g=document.getElementById('grid').innerText||'';return b.indexOf('Type a free-form note for the release plan?')>=0 && g.indexOf('Clarifications needed')>=0;})()", 30)
time.sleep(0.6)
m_f0 = metrics()
wheel(-700, times=3)
m_fu = metrics()
time.sleep(0.8)
m_fu_park = metrics()
check("blocks_free_q", "free_text_question_scrolls_and_parks",
      ok_fq and not m_f0["overlay"] and m_fu["scrollTop"] < m_f0["scrollTop"] - 200
      and abs(m_fu_park["scrollTop"] - m_fu["scrollTop"]) < 5,
      {"seen": ok_fq, "bottom": m_f0["scrollTop"], "up": m_fu["scrollTop"], "park": m_fu_park["scrollTop"], "overlay": m_f0["overlay"]})
wheel_to_bottom()
d.type_text("release note answer ok")
d.press_key("Enter")
ok_fans = wait_js("document.getElementById('blocks').innerText.indexOf('WQS_FREE_ANSWER_OK') >= 0", 30)
time.sleep(0.6)
m_fab = metrics()
wheel(-800, times=2)
m_fau = metrics()
check("blocks_free_q", "free_answer_completes_and_scroll_continues",
      ok_fans and m_fau["scrollTop"] < m_fab["scrollTop"] - 200,
      {"answered": ok_fans, "bottom": m_fab["scrollTop"], "after_wheel": m_fau["scrollTop"]})
wheel_to_bottom()

# --- Generic picker overlay (/orchestrate SelectOption)
d.focus_grid()
d.type_text("/orchestrate")
time.sleep(0.6)
d.press_key("Enter")
ok_pk = wait_js("(function(){var s=document.getElementById('screen');var g=document.getElementById('grid').innerText||'';return s.classList.contains('overlay-mode') && g.indexOf('Orchestration template:')>=0;})()", 20)
time.sleep(0.5)
m_p0 = metrics()
wheel(-700, times=3)
m_pu = metrics()
time.sleep(0.8)
m_pu_park = metrics()
d.screenshot("blocks_picker_overlay_scrolled_up", check=False)
check("blocks_picker_overlay", "picker_overlay_scrolls_and_parks",
      ok_pk and m_pu["scrollTop"] < m_p0["scrollTop"] - 200 and m_pu["blocksHits"] >= 6
      and abs(m_pu_park["scrollTop"] - m_pu["scrollTop"]) < 5,
      {"seen": ok_pk, "bottom": m_p0["scrollTop"], "up": m_pu["scrollTop"], "park": m_pu_park["scrollTop"],
       "blocksHits": m_pu["blocksHits"], "hitSamples": m_pu["hitSamples"]})
wheel_to_bottom()
d.press_key("Escape")
ok_pk_close = wait_js("!document.getElementById('screen').classList.contains('overlay-mode')", 15)
time.sleep(0.5)
blocks_txt = d.page_state().get("blocks") or ""
check("blocks_picker_overlay", "escape_closes_overlay_and_preserves_blocks",
      ok_pk_close and "WQS_FREE_ANSWER_OK" in blocks_txt,
      {"closed": ok_pk_close})

# --- Cells plane leg (--server-cells)
open_plane(cells_port, "cells")
send_prompt("WQS_CHIST_MARKER fill cells scrollback")
ok_ch = wait_js("document.getElementById('scrollback') && document.getElementById('scrollback').innerText.indexOf('WQS_CHIST_') >= 0", 25)
time.sleep(0.8)
send_prompt("WQS_COPT_MARKER cells option question")
ok_co = wait_js("(function(){var g=document.getElementById('grid').innerText||'';return g.indexOf('Choose a cell-plane option?')>=0 && g.indexOf('cell_opt_two')>=0;})()", 25)
time.sleep(0.6)
m_c0 = metrics()
wheel(-700, times=4)
m_cu = metrics()
time.sleep(1.0)
m_cu_park = metrics()
d.screenshot("cells_option_question_scrolled_up", check=False)
check("cells_option_q", "cells_question_wheel_up_scrolls_and_parks",
      ok_ch and ok_co and not m_c0["overlay"] and m_c0["maxScroll"] > 200
      and m_cu["scrollTop"] < m_c0["scrollTop"] - 150
      and abs(m_cu_park["scrollTop"] - m_cu["scrollTop"]) < 5,
      {"seen_h": ok_ch, "seen_q": ok_co, "bottom": m_c0["scrollTop"], "up": m_cu["scrollTop"],
       "park": m_cu_park["scrollTop"], "maxScroll": m_cu["maxScroll"], "sbRows": m_cu["sbChildren"],
       "gridH": m_cu["gridH"]})
wheel_to_bottom()
d.press_key("Escape")
ok_cdone = wait_js("(function(){var b=document.getElementById('blocks');var g=document.getElementById('grid').innerText||'';return (b && b.innerText.indexOf('WQS_COPT_DONE')>=0) || g.indexOf('WQS_COPT_DONE')>=0;})()", 30)
check("cells_option_q", "cells_question_escape_completes_turn", ok_cdone, {"done": ok_cdone})

failed = [c for c in checks if not c[2]]
print(f"WEBUI_QUESTION_SCROLL_SUMMARY total={len(checks)} failed={len(failed)}", flush=True)
if failed:
    print("FAILED_CHECKLIST=" + repr(failed), flush=True)
sys.exit(0 if not failed else 1)
PY
then
  rc_webui=0
else
  rc_webui=$?
fi
cat "$E2E_ROOT/webui_driver.out"

# ---------------------------------------------------------------- TUI leg

rc_tui=0
if "$PTYDRIVE" --bin "$GOA_BIN" --dir "$PROJ_TUI" --log "$E2E_ROOT/tui.raw" \
  --expect "mock-chat" \
  --send "WQS_TUI_HIST_MARKER" \
  --expect "WQS_TUI_HIST_090" \
  --send "WQS_TUI_OPT_MARKER" \
  --expect "Clarifications needed" \
  --expect "Which release channel for TUI?" \
  --expect "tui_opt_alpha" \
  --expect "tui_opt_gamma" \
  --send-raw $'\x1b[B' \
  --expect "› tui_opt_beta" \
  --send-raw $'\r' \
  --wait-output "WQS_TUI_OPT_ANSWER_OK" \
  --timeout 120s --settle 1s > "$E2E_ROOT/tui_ptydrive.log" 2>&1; then
  rc_tui=0
else
  rc_tui=$?
fi
cat "$E2E_ROOT/tui_ptydrive.log"

python3 - "$rc_webui" "$rc_tui" <<'PY'
import re
import sys

rc_webui, rc_tui = int(sys.argv[1]), int(sys.argv[2])
root = __import__("os").environ["E2E_ROOT"]
tsv = root + "/results.tsv"
rows = open(tsv, encoding="utf-8").read().splitlines()[1:]

ansi = re.compile(rb"\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[=>]")
raw = open(root + "/tui.raw", "rb").read() if __import__("os").path.exists(root + "/tui.raw") else b""
plain = ansi.sub(b"", raw).decode("utf-8", "replace")

extra = []
extra.append(("tui_question", "ptydrive_exit_zero", rc_tui == 0, f"rc={rc_tui}"))
extra.append(("tui_question", "early_history_reaches_terminal_stream", "WQS_TUI_HIST_001" in plain,
              f"WQS_TUI_HIST_001_in_stream={'WQS_TUI_HIST_001' in plain}"))
extra.append(("tui_question", "synthesis_after_option_answer_rendered", "WQS_TUI_OPT_ANSWER_OK" in plain,
              f"WQS_TUI_OPT_ANSWER_OK_in_stream={'WQS_TUI_OPT_ANSWER_OK' in plain}"))
extra.append(("harness", "webui_driver_exit_zero", rc_webui == 0, f"rc={rc_webui}"))
with open(tsv, "a", encoding="utf-8") as f:
    for sc, name, ok, det in extra:
        st = "PASS" if ok else "FAIL"
        f.write(f"{sc}\t{name}\t{st}\t{det}\n")
        print(f"{st} [{sc}] {name} :: {det}", flush=True)

all_rows = open(tsv, encoding="utf-8").read().splitlines()[1:]
npass = sum(1 for r in all_rows if "\tPASS\t" in r)
nfail = sum(1 for r in all_rows if "\tFAIL\t" in r)
print(f"WQS_RESULTS_TSV pass={npass} fail={nfail}", flush=True)
sys.exit(0 if (npass > 0 and nfail == 0 and rc_webui == 0 and rc_tui == 0) else 1)
PY
