#!/usr/bin/env python3
"""Independent evidence verifier for e2e/orchestration_templates_deterministic.sh.

Reads the two sub-suite result TSVs plus their on-disk artifacts and produces the
combined lowercase-status results.tsv, summary.json, verification.json, and
README.txt in --out-dir.

Never writes matched credential strings or environment variable values into any
report: findings are reported only as (file, rule-name) pairs.
"""

from __future__ import annotations

import argparse
import datetime as dt
import json
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path
from urllib.parse import urlparse

LOOPBACK_HOSTS = {"127.0.0.1", "localhost", "::1"}
ALLOWED_API_KEYS = {"", "mock-key"}
MOCK_MODELS = {"mock-orch", "mock-work"}
EXPECTED_ARTIFACT = b"MOCK_WORKER_ARTIFACT_OK\n"

CREDENTIAL_RULES = [
    ("anthropic_api_key", re.compile(rb"sk-ant-[A-Za-z0-9_-]{16,}")),
    ("openrouter_api_key", re.compile(rb"sk-or-v1-[A-Za-z0-9]{32,}")),
    ("openai_project_key", re.compile(rb"sk-proj-[A-Za-z0-9_-]{16,}")),
    ("openai_legacy_key", re.compile(rb"\bsk-[A-Za-z0-9]{40,}\b")),
    ("github_pat", re.compile(rb"(?:ghp_|gho_)[A-Za-z0-9]{30,}")),
    ("github_fine_grained_pat", re.compile(rb"github_pat_[A-Za-z0-9_]{40,}")),
    ("slack_token", re.compile(rb"xox[baprs]-[A-Za-z0-9-]{20,}")),
    ("aws_access_key_id", re.compile(rb"\bAKIA[0-9A-Z]{16}\b")),
    ("private_key_block", re.compile(rb"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----")),
]

API_KEY_ASSIGN = re.compile(
    rb"""api_key["']?\s*[:=]\s*["']?([A-Za-z0-9_\-./+=]{8,})"""
)
SAFE_API_KEY_VALUES = {b"mock-key", b"REDACTED", b"<redacted>", b"redacted"}


def clean_field(value) -> str:
    return str(value).replace("\t", " ").replace("\r", " ").replace("\n", " ")


def load_yaml_json(path: Path):
    ruby = shutil.which("ruby") or "/usr/bin/ruby"
    proc = subprocess.run(
        [ruby, "-ryaml", "-rjson", "-e", "print JSON.generate(YAML.load_file(ARGV[0]))", str(path)],
        capture_output=True,
        text=True,
        timeout=15,
    )
    if proc.returncode != 0:
        raise RuntimeError(f"ruby YAML parse failed for {path}: {proc.stderr.strip()}")
    return json.loads(proc.stdout)


def merge_subsuite_rows(out_dir: Path, suite: str) -> tuple[list[tuple], int, int]:
    rows: list[tuple] = []
    path = out_dir / suite / "results.tsv"
    passes = fails = 0
    if not path.is_file():
        return rows, 0, 0
    for lineno, raw in enumerate(path.read_text(encoding="utf-8", errors="replace").splitlines()):
        if not raw.strip():
            continue
        parts = raw.split("\t")
        if lineno == 0 and parts[0] == "scenario":
            continue
        parts += [""] * (4 - len(parts))
        scen, assertion, raw_status = parts[0], parts[1], parts[2].strip().upper()
        detail = " ".join(parts[3:])
        status = "pass" if raw_status == "PASS" else "fail"
        if status == "pass":
            passes += 1
        else:
            fails += 1
        rows.append((suite, scen, assertion, status, detail))
    return rows, passes, fails


def check_unit_tests_log(out_dir: Path) -> tuple[bool, str]:
    log = out_dir / "unit_tests.log"
    if not log.is_file():
        return False, "unit_tests.log missing"
    text = log.read_text(encoding="utf-8", errors="replace")
    ok_pkgs = set(re.findall(r"^ok\s+(github\.com/pijalu/goa/\S+)", text, re.M))
    want = {
        "github.com/pijalu/goa/config",
        "github.com/pijalu/goa/core/commands",
        "github.com/pijalu/goa/core/commands/help",
    }
    has_fail = bool(re.search(r"^FAIL\s+github\.com/pijalu/goa/", text, re.M))
    missing = sorted(want - ok_pkgs)
    ok = not missing and not has_fail
    return ok, f"ok_pkgs={sorted(ok_pkgs)} missing={missing} has_fail={has_fail}"


def check_environment_isolation(out_dir: Path, args, real_home: Path) -> tuple[bool, str]:
    os_home_dirs = sorted(
        p for p in out_dir.glob("tui/scenario_*/os_home") if p.is_dir()
    ) + ([out_dir / "webui" / "os_home"] if (out_dir / "webui" / "os_home").is_dir() else [])
    goa_home_dirs = sorted(
        p for p in out_dir.glob("tui/scenario_*/home/.goa") if p.is_dir()
    ) + ([out_dir / "webui" / "home" / ".goa"] if (out_dir / "webui" / "home" / ".goa").is_dir() else [])
    problems = []
    if len(os_home_dirs) < 4:
        problems.append(f"expected >=4 scenario os_home dirs, found {len(os_home_dirs)}")
    if len(goa_home_dirs) < 4:
        problems.append(f"expected >=4 scenario GOA_HOME .goa dirs, found {len(goa_home_dirs)}")
    out_real = out_dir.resolve()
    for d in os_home_dirs + goa_home_dirs:
        rd = d.resolve()
        if out_real not in rd.parents and rd != out_real:
            problems.append(f"{d} escapes evidence root")
        if rd == real_home.resolve():
            problems.append(f"{d} equals real HOME")
    return not problems, "; ".join(problems) or f"os_home={len(os_home_dirs)} goa_home={len(goa_home_dirs)} isolated"


def check_providers(out_dir: Path) -> tuple[list[str], list[str], list[str], set[int]]:
    home_cfgs = sorted(out_dir.glob("tui/scenario_*/home/.goa/config.yaml")) + sorted(
        out_dir.glob("webui/home/.goa/config.yaml")
    )
    loopback_details: list[str] = []
    key_details: list[str] = []
    provider_details: list[str] = []
    ports: set[int] = set()
    if len(home_cfgs) < 4:
        loopback_details.append(f"expected >=4 home configs, found {len(home_cfgs)}")
    for cfg_path in home_cfgs:
        try:
            data = load_yaml_json(cfg_path)
        except Exception as exc:  # noqa: BLE001
            loopback_details.append(f"{cfg_path}: parse error {exc}")
            key_details.append(f"{cfg_path}: parse error")
            provider_details.append(f"{cfg_path}: parse error")
            continue
        rel = str(cfg_path.relative_to(out_dir))
        if data.get("active_provider") != "mock":
            provider_details.append(f"{rel} active_provider={data.get('active_provider')!r}")
        providers = data.get("providers") or []
        if not providers:
            loopback_details.append(f"{rel} has no providers")
        for prov in providers:
            pid = prov.get("id")
            ep = str(prov.get("endpoint") or "")
            u = urlparse(ep)
            port = u.port or (443 if u.scheme == "https" else 80)
            if pid != "mock":
                provider_details.append(f"{rel} provider id={pid!r}")
            if u.scheme != "http" or (u.hostname or "") not in LOOPBACK_HOSTS or not port:
                loopback_details.append(f"{rel} non-loopback/invalid endpoint {ep!r}")
            else:
                ports.add(port)
            ak = prov.get("api_key")
            if ak is not None and ak not in ALLOWED_API_KEYS:
                key_details.append(f"{rel} provider {pid} non-dummy api_key value present (value withheld)")
    for cfg_path in sorted(out_dir.rglob(".goa/config.yaml")):
        rel_parts = cfg_path.relative_to(out_dir).parts
        if "home" in rel_parts:
            continue
        try:
            pdata = load_yaml_json(cfg_path)
        except Exception as exc:  # noqa: BLE001
            provider_details.append(f"{cfg_path} parse error {exc}")
            continue
        ap = pdata.get("active_provider")
        if ap is not None and ap != "mock":
            provider_details.append(f"{cfg_path.relative_to(out_dir)} active_provider={ap!r}")
        for prov in pdata.get("providers") or []:
            ep = str(prov.get("endpoint") or "")
            u = urlparse(ep)
            if u.hostname and u.hostname not in LOOPBACK_HOSTS:
                loopback_details.append(f"{cfg_path.relative_to(out_dir)} non-loopback endpoint {ep!r}")
    return loopback_details, key_details, provider_details, ports


def check_mock_logs(out_dir: Path) -> tuple[bool, str]:
    details = []
    ok = True
    for suite in ("tui", "webui"):
        log = out_dir / suite / "mock_requests.log"
        if not log.is_file():
            ok = False
            details.append(f"{suite}: mock_requests.log missing")
            continue
        text = log.read_text(encoding="utf-8", errors="replace")
        posts = text.count("POST /v1/chat/completions")
        bad_urls = []
        for u in re.findall(r"https?://[^\s\"']+", text):
            host = (urlparse(u).hostname or "").lower()
            if host not in LOOPBACK_HOSTS:
                bad_urls.append(u)
        if posts <= 0 or bad_urls:
            ok = False
        details.append(f"{suite}: chat_posts={posts} non_loopback_urls={len(bad_urls)}")
    return ok, "; ".join(details)


def check_run_events(out_dir: Path) -> tuple[bool, str]:
    tui_runs = sorted(out_dir.glob("tui/scenario_*/proj/.goa/orchestrator/*/events.jsonl"))
    webui_runs = sorted(out_dir.glob("webui/proj/.goa/orchestrator/*/events.jsonl"))
    all_ev = sorted(out_dir.rglob("*events.jsonl"))
    ok_runs = 0
    total_runs = 0
    bad_models = []
    for ev_path in all_ev:
        try:
            events = [json.loads(line) for line in ev_path.read_text(encoding="utf-8").splitlines() if line.strip()]
        except Exception as exc:  # noqa: BLE001
            bad_models.append(f"{ev_path.name}: json error {exc}")
            continue
        for ev in events:
            if ev.get("type") == "agent_started":
                model = ev.get("model")
                prov = (ev.get("payload") or {}).get("provider")
                if model not in MOCK_MODELS or prov != "mock":
                    bad_models.append(f"{ev_path.name}: model={model!r} provider={prov!r}")
    for run_ev in tui_runs + webui_runs:
        total_runs += 1
        lines = run_ev.read_text(encoding="utf-8").splitlines()
        fins = [json.loads(l) for l in lines if '"type":"run_finished"' in l]
        if len(fins) == 1 and (fins[0].get("payload") or {}).get("ok") is True:
            ok_runs += 1
    ok = (
        len(tui_runs) == 2
        and len(webui_runs) == 2
        and ok_runs == 4
        and total_runs == 4
        and not bad_models
    )
    detail = (
        f"run_files tui={len(tui_runs)} webui={len(webui_runs)} "
        f"ok_runs={ok_runs}/{total_runs} bad_agent_models={len(bad_models)}"
    )
    if bad_models:
        detail += " sample=" + clean_field(bad_models[0])[:120]
    return ok, detail


def check_artifacts(out_dir: Path) -> tuple[bool, str]:
    expected_files = [
        out_dir / "tui" / "scenario_b" / "proj" / "worker-artifact.txt",
        out_dir / "tui" / "scenario_c" / "proj" / "worker-artifact.txt",
        out_dir / "webui" / "proj" / "worker-artifact.txt",
    ]
    matched = 0
    for p in expected_files:
        if p.is_file() and p.read_bytes() == EXPECTED_ARTIFACT:
            matched += 1
    return matched == len(expected_files), f"exact_24_byte_artifacts={matched}/{len(expected_files)}"


def scan_credentials(out_dir: Path) -> tuple[list[dict], int]:
    findings: list[dict] = []
    scanned = 0
    for path in sorted(out_dir.rglob("*")):
        if not path.is_file() or path.is_symlink():
            continue
        scanned += 1
        rel = str(path.relative_to(out_dir))
        try:
            data = path.read_bytes()
        except OSError:
            findings.append({"file": rel, "rule": "unreadable_file"})
            continue
        for rule_name, rx in CREDENTIAL_RULES:
            if rx.search(data):
                findings.append({"file": rel, "rule": rule_name})
        for m in API_KEY_ASSIGN.finditer(data):
            val = m.group(1)
            if val in SAFE_API_KEY_VALUES:
                continue
            if val.startswith(b"${") or b"REDACTED" in val or b"****" in val:
                continue
            findings.append({"file": rel, "rule": "non_mock_api_key_literal"})
            break
    return findings, scanned


def collect_test_ports(out_dir: Path, config_ports: set[int]) -> set[int]:
    ports = set(config_ports)
    for path in list(out_dir.rglob("cleanup.txt")) + list(out_dir.rglob("results.tsv")):
        text = path.read_text(encoding="utf-8", errors="replace")
        for m in re.finditer(r"\bport=(\d+)", text):
            ports.add(int(m.group(1)))
    return ports


def port_has_listener(port: int, lsof_bin: str | None) -> bool:
    if lsof_bin:
        proc = subprocess.run(
            [lsof_bin, "-nP", f"-iTCP:{port}", "-sTCP:LISTEN", "-t"],
            capture_output=True, text=True, timeout=10,
        )
        return bool(proc.stdout.strip())
    import socket
    with socket.socket() as s:
        return s.connect_ex(("127.0.0.1", port)) == 0


def self_and_ancestor_pids() -> set[int]:
    proc = subprocess.run(["ps", "-eo", "pid=,ppid="], capture_output=True, text=True, timeout=10)
    ppid_of = {}
    for line in proc.stdout.splitlines():
        parts = line.split()
        if len(parts) == 2 and parts[0].isdigit() and parts[1].isdigit():
            ppid_of[int(parts[0])] = int(parts[1])
    chain = set()
    cur = os.getpid()
    while cur and cur in ppid_of and cur not in chain:
        chain.add(cur)
        cur = ppid_of[cur]
    chain.add(os.getpid())
    return chain


def pid_alive(pid: int) -> bool:
    proc = subprocess.run(["ps", "-p", str(pid), "-o", "stat="], capture_output=True, text=True, timeout=10)
    st = proc.stdout.strip()
    return bool(st) and not st.startswith("Z")


def daemons_for_sock_dir(sock_dir: str) -> list[int]:
    target = "AGENT_BROWSER_" + "SOCKET_DIR=" + os.path.abspath(sock_dir)
    out = subprocess.run(
        ["ps", "eww", "-ax", "-o", "pid=,args="], capture_output=True, text=True, timeout=15
    ).stdout
    skip = self_and_ancestor_pids()
    found = []
    for ln in out.splitlines():
        parts = ln.strip().split()
        if len(parts) < 2 or not parts[0].isdigit():
            continue
        pid = int(parts[0])
        if pid in skip:
            continue
        if target in parts[1:]:
            found.append(pid)
    return found


def check_cleanup(out_dir: Path, args, ports: set[int]) -> dict:
    lsof_bin = shutil.which("lsof") or ("/usr/sbin/lsof" if os.path.exists("/usr/sbin/lsof") else None)
    busy_ports = sorted(p for p in sorted(ports) if port_has_listener(p, lsof_bin))

    ps_out = subprocess.run(["ps", "-eo", "pid=,args="], capture_output=True, text=True, timeout=10).stdout
    skip_pids = self_and_ancestor_pids()
    raw_paths = [args.goa_bin, args.ptydrive, args.run_tmp, args.clean_home, str(out_dir)]
    markers = ["goa-webui-tpl-"]
    for p in raw_paths:
        markers.extend({os.path.abspath(p), os.path.realpath(p)})
    udd_markers = []
    cleanup_txt = out_dir / "webui" / "cleanup.txt"
    if cleanup_txt.is_file():
        for m in re.finditer(r"\budd=(\S+)", cleanup_txt.read_text(encoding="utf-8", errors="replace")):
            if m.group(1) and m.group(1) != '""':
                udd_markers.append(m.group(1).strip('"'))
    leftover_procs = []
    for line in ps_out.splitlines():
        line = line.strip()
        if not line:
            continue
        pid_s, _, cmd = line.partition(" ")
        if not pid_s.isdigit():
            continue
        if int(pid_s) in skip_pids:
            continue
        if "orchestration_templates_evidence.py" in cmd:
            continue
        if any(mk in cmd for mk in markers + udd_markers):
            leftover_procs.append(f"pid={pid_s} cmd={cmd[:140]}")

    dead_checks = []
    for suite in ("tui", "webui"):
        tsv = out_dir / suite / "results.tsv"
        if not tsv.is_file():
            continue
        for row in tsv.read_text(encoding="utf-8", errors="replace").splitlines():
            parts = row.split("\t")
            if len(parts) < 4 or parts[0] != "cleanup":
                continue
            assertion = parts[1]
            if assertion not in {"mock_server_stopped", "mock_pid_stopped", "server_pid_stopped", "chrome_root_stopped"}:
                continue
            m = re.search(r"\bpid=(\d+)", parts[3])
            if m:
                pid = int(m.group(1))
                if pid_alive(pid):
                    dead_checks.append(f"{suite}:{assertion}:pid={pid}")

    agent_browser_bin = shutil.which("agent-browser") or "/opt/homebrew/bin/agent-browser"
    session_details = []
    sessions_ok = True
    envs = [
        ("ambient_home", None),
        ("isolated_clean_home", {
            "PATH": os.environ.get("PATH", "/usr/bin:/bin:/usr/local/bin"),
            "HOME": args.clean_home,
            "TMPDIR": os.environ.get("TMPDIR", "/tmp"),
        }),
    ]
    for label, env in envs:
        proc = subprocess.run([agent_browser_bin, "session", "list"], capture_output=True, text=True, timeout=20, env=env)
        has_tpl = "goa-webui-tpl-" in (proc.stdout + proc.stderr)
        if proc.returncode != 0 or has_tpl:
            sessions_ok = False
        session_details.append(f"{label}:rc={proc.returncode},has_template_session={has_tpl}")

    # Daemon PIDs recorded as stopped by runner, plus live sweep by socket dir.
    recorded_daemon_pids = []
    dp_file = out_dir / "daemon_pids.txt"
    if dp_file.is_file():
        for tok in dp_file.read_text(encoding="utf-8").split():
            if tok.isdigit():
                recorded_daemon_pids.append(int(tok))
    alive_recorded_daemons = [p for p in recorded_daemon_pids if pid_alive(p)]
    live_sock_daemons = daemons_for_sock_dir(args.sock_dir)

    return {
        "recorded_daemon_pids": recorded_daemon_pids,
        "alive_recorded_daemon_pids": alive_recorded_daemons,
        "live_daemons_for_sock_dir": live_sock_daemons,
        "agent_browser_daemons_stopped": not alive_recorded_daemons and not live_sock_daemons,
        "ports_checked": sorted(ports),
        "busy_ports": busy_ports,
        "all_ports_free": len(ports) >= 3 and not busy_ports,
        "leftover_processes": leftover_procs,
        "no_leftover_owned_processes": not leftover_procs,
        "alive_owned_pids_from_cleanup_rows": dead_checks,
        "all_owned_cleanup_pids_dead": not dead_checks,
        "agent_browser_sessions_clean": sessions_ok,
        "agent_browser_session_details": session_details,
    }


def write_outputs(out_dir: Path, rows: list[tuple], summary: dict, verification: dict) -> None:
    # Headerless by contract (see README.txt): col 4 is literally pass|fail on
    # every line so column-oriented status checks never trip on a header label.
    with (out_dir / "results.tsv").open("w", encoding="utf-8") as f:
        for r in rows:
            f.write("\t".join(clean_field(c) for c in r) + "\n")

    (out_dir / "summary.json").write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8")
    (out_dir / "verification.json").write_text(json.dumps(verification, indent=2) + "\n", encoding="utf-8")

    readme = (
        "Deterministic Orchestration-Template Integration Evidence\n"
        "=========================================================\n\n"
        "Reproduce from repo root (no credentials or LM Studio required):\n\n"
        "    e2e/orchestration_templates_deterministic.sh\n\n"
        "What was run:\n"
        "  - Unit guards: go test ./config ./core/commands ./core/commands/help under a scrubbed env.\n"
        "  - Native PTY TUI:  e2e/template_tui_mock.sh (e2e/ptydrive + mockllm on 127.0.0.1).\n"
        "  - Headless WebUI:  e2e/template_webui_mock.sh (goa server + headless Chromium via agent-browser).\n\n"
        "Files:\n"
        "  results.tsv        Headerless combined assertions: suite<TAB>scenario<TAB>assertion<TAB>pass|fail<TAB>detail.\n"
        "                     Status column (col 4) is lowercase 'pass' or 'fail' on every line.\n"
        "  summary.json       Aggregate pass/fail counts, exit codes, and environment/cleanup facts.\n"
        "  verification.json  Detailed loopback, credential-scan, PID, port, and browser cleanup checks.\n"
        "  env_audit.json     Names (never values) of environment variables visible in scrubbed child env.\n"
        "  tui/, webui/       Raw per-suite evidence: sub-suite results.tsv, events.jsonl, screens/DOM,\n"
        "                     screenshots, mock request logs, config snapshots, cleanup.txt reports.\n"
        "  unit_tests.log     Unit test output. tui.stdout.log / webui.stdout.log: sub-suite stdout/stderr.\n\n"
        "Credential and isolation properties:\n"
        "  - All child processes run under `env -i` with a minimal allowlist (no *_API_KEY, *_TOKEN,\n"
        "    *_SECRET, *_PASSWORD, SSH_AUTH_SOCK, proxy vars, or user GOA_* overrides).\n"
        "  - Providers point ONLY at http://127.0.0.1:<ephemeral-port>/v1 with dummy key 'mock-key'.\n"
        "  - HOME and GOA_HOME are scratch directories inside evidence/temp dirs; real ~/.goa is never\n"
        "    modified (hash compared before and after the run).\n"
        "  - WebUI uses headless Chromium only, closes ONLY its own named agent-browser session, and\n"
        "    force-stops its owned goa server (which ignores SIGINT/SIGTERM).\n"
        "  - agent-browser daemons run under a dedicated short AGENT_BROWSER_SOCKET_DIR (staying well\n"
        "    under macOS's 103-byte Unix socket path limit) and are all stopped after the WebUI run.\n"
    )
    (out_dir / "README.txt").write_text(readme, encoding="utf-8")


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", required=True)
    ap.add_argument("--tui-rc", type=int, required=True)
    ap.add_argument("--webui-rc", type=int, required=True)
    ap.add_argument("--unit-rc", type=int, required=True)
    ap.add_argument("--user-config-unchanged", required=True)
    ap.add_argument("--env-audit", required=True)
    ap.add_argument("--real-home", required=True)
    ap.add_argument("--clean-home", required=True)
    ap.add_argument("--sock-dir", required=True)
    ap.add_argument("--run-tmp", required=True)
    ap.add_argument("--goa-bin", required=True)
    ap.add_argument("--ptydrive", required=True)
    ap.add_argument("--git-head", default="unknown")
    ap.add_argument("--goa-sha256", default="")
    ap.add_argument("--started-at", default="")
    ap.add_argument("--duration-sec", type=float, default=0.0)
    args = ap.parse_args()

    out_dir = Path(args.out_dir).resolve()
    rows: list[tuple] = []

    def add(suite: str, scen: str, assertion: str, ok: bool, detail: str = "") -> None:
        rows.append((suite, scen, assertion, "pass" if ok else "fail", detail))

    # 1. Merge sub-suite assertion rows and record suite exit codes.
    suite_stats = {}
    for suite, rc in (("tui", args.tui_rc), ("webui", args.webui_rc)):
        sub_rows, passes, fails = merge_subsuite_rows(out_dir, suite)
        rows.extend(sub_rows)
        add(suite, "suite", "exit_code_zero", rc == 0, f"exit_code={rc}")
        add(suite, "suite", "all_subsuite_assertions_pass", len(sub_rows) > 0 and fails == 0,
            f"pass={passes} fail={fails} total={len(sub_rows)}")
        suite_stats[suite] = {"exit_code": rc, "pass": passes, "fail": fails, "total": len(sub_rows)}

    # 2. Unit test guards.
    add("runner", "unit_tests", "exit_code_zero", args.unit_rc == 0, f"exit_code={args.unit_rc}")
    unit_log_ok, unit_log_detail = check_unit_tests_log(out_dir)
    add("runner", "unit_tests", "unit_tests_log_ok", unit_log_ok, unit_log_detail)

    # 3. Scrubbed environment & home isolation.
    env_ok = False
    try:
        env_audit = json.loads(Path(args.env_audit).read_text(encoding="utf-8"))
        sens = env_audit.get("sensitive_env_names", ["<missing-key>"])
        env_ok = env_audit.get("scrubbed") is True and sens == []
        add("runner", "environment", "child_env_no_credentials", env_ok,
            f"sensitive_env_names={sens} total_env_vars={len(env_audit.get('env_names', []))}")
    except Exception as exc:  # noqa: BLE001
        sens = ["<env-audit-unreadable>"]
        add("runner", "environment", "child_env_no_credentials", False, f"env_audit error: {exc}")

    iso_ok, iso_detail = check_environment_isolation(out_dir, args, Path(args.real_home))
    add("runner", "environment", "isolated_home_and_goa_home", iso_ok, iso_detail)
    user_unchanged = args.user_config_unchanged == "1"
    add("runner", "environment", "real_user_config_unchanged", user_unchanged,
        "real ~/.goa/config.yaml sha256 identical before and after run")

    # 4. Loopback-only mock provider and dummy key checks.
    lb_bad, key_bad, prov_bad, config_ports = check_providers(out_dir)
    add("runner", "mock_isolation", "provider_endpoints_loopback_only", not lb_bad,
        f"non_loopback={len(lb_bad)}" + (f" first={clean_field(lb_bad[0])}" if lb_bad else ""))
    add("runner", "mock_isolation", "only_dummy_mock_api_key", not key_bad,
        f"non_dummy_keys={len(key_bad)} allowed={sorted(ALLOWED_API_KEYS)}")
    add("runner", "mock_isolation", "active_provider_mock_everywhere", not prov_bad,
        f"violations={len(prov_bad)}" + (f" first={clean_field(prov_bad[0])}" if prov_bad else ""))

    mock_log_ok, mock_log_detail = check_mock_logs(out_dir)
    add("runner", "mock_isolation", "mock_llm_received_requests", mock_log_ok, mock_log_detail)
    ev_ok, ev_detail = check_run_events(out_dir)
    add("runner", "mock_isolation", "runs_completed_with_mock_models_only", ev_ok, ev_detail)
    art_ok, art_detail = check_artifacts(out_dir)
    add("runner", "artifacts", "worker_artifact_exact_bytes", art_ok, art_detail)

    # 5. Credential scan across ALL evidence files (including logs, raw PTY, PNGs).
    findings, scanned = scan_credentials(out_dir)
    add("runner", "credentials", "evidence_credential_scan_clean", not findings,
        f"files_scanned={scanned} findings={len(findings)}"
        + (f" first={findings[0]['file']}:{findings[0]['rule']}" if findings else ""))

    # 6. Process, port, and browser cleanup checks.
    ports = collect_test_ports(out_dir, config_ports)
    cleanup = check_cleanup(out_dir, args, ports)
    add("runner", "cleanup", "all_test_ports_free", cleanup["all_ports_free"],
        f"ports={sorted(ports)} busy={cleanup['busy_ports']}")
    add("runner", "cleanup", "no_leftover_owned_processes", cleanup["no_leftover_owned_processes"],
        f"leftover={len(cleanup['leftover_processes'])}"
        + (f" first={clean_field(cleanup['leftover_processes'][0])}" if cleanup["leftover_processes"] else ""))
    add("runner", "cleanup", "all_owned_cleanup_pids_dead", cleanup["all_owned_cleanup_pids_dead"],
        f"still_alive={cleanup['alive_owned_pids_from_cleanup_rows']}")
    add("runner", "cleanup", "agent_browser_no_template_sessions", cleanup["agent_browser_sessions_clean"],
        "; ".join(cleanup["agent_browser_session_details"]))
    add("runner", "cleanup", "agent_browser_daemons_stopped", cleanup["agent_browser_daemons_stopped"],
        f"stopped_daemon_pids={cleanup['recorded_daemon_pids']} "
        f"alive_recorded={cleanup['alive_recorded_daemon_pids']} live_for_sock_dir={cleanup['live_daemons_for_sock_dir']}")

    combined_pass = sum(1 for r in rows if r[3] == "pass")
    combined_fail = sum(1 for r in rows if r[3] == "fail")
    ok = combined_fail == 0 and combined_pass > 0

    finished_at = dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    summary = {
        "ok": ok,
        "suite": "orchestration-templates-deterministic",
        "git_head": args.git_head,
        "goa_sha256": args.goa_sha256,
        "started_at": args.started_at,
        "finished_at": finished_at,
        "duration_sec": args.duration_sec,
        "environment": {
            "child_env_scrubbed": env_ok,
            "sensitive_env_names": sens,
            "user_config_unchanged": user_unchanged,
            "home_isolation_ok": iso_ok,
            "loopback_endpoints_only": not lb_bad,
            "only_dummy_api_key": not key_bad,
        },
        "suites": suite_stats,
        "unit_tests": {"exit_code": args.unit_rc, "ok": args.unit_rc == 0 and unit_log_ok},
        "credential_scan": {"files_scanned": scanned, "findings_count": len(findings), "findings": findings},
        "cleanup": {
            "all_ports_free": cleanup["all_ports_free"],
            "ports_checked": sorted(ports),
            "no_leftover_owned_processes": cleanup["no_leftover_owned_processes"],
            "all_owned_cleanup_pids_dead": cleanup["all_owned_cleanup_pids_dead"],
            "agent_browser_sessions_clean": cleanup["agent_browser_sessions_clean"],
            "agent_browser_daemons_stopped": cleanup["agent_browser_daemons_stopped"],
        },
        "combined": {"pass": combined_pass, "fail": combined_fail, "total": len(rows)},
    }
    verification = {
        "summary_ok": ok,
        "credential_findings": findings,
        "non_loopback_endpoints": lb_bad,
        "non_dummy_key_notes": key_bad,
        "provider_id_violations": prov_bad,
        "isolation_problems": iso_detail,
        "cleanup": cleanup,
    }
    write_outputs(out_dir, rows, summary, verification)

    print(f"Combined results: {combined_pass} pass / {combined_fail} fail (total {len(rows)})")
    print(f"TUI: {suite_stats['tui']['pass']} pass / {suite_stats['tui']['fail']} fail (exit {args.tui_rc})")
    print(f"WebUI: {suite_stats['webui']['pass']} pass / {suite_stats['webui']['fail']} fail (exit {args.webui_rc})")
    print(f"Credential scan: {scanned} files scanned, {len(findings)} findings")
    print(f"Ports free: {cleanup['all_ports_free']} ({len(ports)} checked); leftover processes: {len(cleanup['leftover_processes'])}")
    for r in rows:
        if r[3] != "pass":
            print(f"FAIL: {r[0]} / {r[1]} / {r[2]} -> {r[4]}", file=sys.stderr)
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
