#!/usr/bin/env python3
"""Shared helpers for opt-in live Kimi orchestration e2e (spec §13).

Credential safety invariants:
  - The real Kimi API key is read from ~/.goa/config.yaml into memory only.
  - Child `goa` processes receive the key ONLY via KIMI_CODE_API_KEY env
    (GoA's provider resolution falls back to catalog env vars when config
    api_key and auth store are empty).
  - No YAML/config/log/report/screenshot ever contains api_key or the key.
  - All HTTP preflight requests pass Authorization in urllib headers (never
    command-line argv, never temp header files).
"""

import argparse
import base64
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.request

PROVIDER_ID = "kimi-code"
PROVIDER_NAME = "Kimi Code"
ORCH_WIRE = "k3.1-pro"
WORKER_WIRE = "k3.2-flash"
SESSION_WIRE = "k3-256k"
ORCH_THINKING = "xhigh"
WORKER_THINKING = "xhigh"
SESSION_THINKING = "off"
ORCH_ALLOWED_TOOLS = ["read"]
WORKER_ALLOWED_TOOLS = ["read", "write"]

# kimi-code variant profile thinking_level_map maps canonical xhigh -> native max
# on the wire (reasoning_effort="max"); thinking_level off omits reasoning_effort
# for thinking_format "openai". Both configured and wire levels are recorded.
WIRE_THINKING_EFFORT = {"xhigh": "max", "off": None}


def redact(text, key=""):
    s = str(text or "")
    if key and len(key) >= 6:
        s = s.replace(key, "<REDACTED>")
    s = re.sub(r"(?i)(bearer\s+)[A-Za-z0-9._~+/=-]{6,}", r"\1<REDACTED>", s)
    s = re.sub(r"(?i)(api[_-]?key\"?\s*[:=]\s*\"?)[A-Za-z0-9._~+/=-]{8,}", r"\1<REDACTED>", s)
    return s


def sha256_file(path):
    with open(path, "rb") as f:
        return hashlib.sha256(f.read()).hexdigest()


def read_yaml(path):
    p = subprocess.run(
        ["/usr/bin/ruby", "-ryaml", "-rjson", "-e", "print JSON.generate(YAML.load_file(ARGV[0]))", path],
        capture_output=True, text=True, timeout=20,
    )
    if p.returncode != 0:
        raise RuntimeError(f"YAML read failed for {path}: {p.stderr.strip()[:200]}")
    return json.loads(p.stdout)


def write_yaml_json(path, obj):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    # JSON is a subset of YAML 1.2; Goa parses it via its YAML loader.
    text = json.dumps(obj, indent=2)
    low = text.lower()
    if '"api_key"' in low or '"apikey"' in low:
        raise ValueError("refusing to write config containing api_key")
    with open(path, "w", encoding="utf-8") as f:
        f.write(text)
        f.write("\n")
    os.chmod(path, 0o600)


def real_user_cfg_path():
    # Uses REALHOME if set (caller passes real home explicitly), else HOME before isolation.
    base = os.environ.get("LIVE_KIMI_REAL_HOME") or os.path.expanduser("~")
    return os.path.join(base, ".goa", "config.yaml")


def load_real_kimi(real_cfg_path=None):
    path = real_cfg_path or real_user_cfg_path()
    cfg = read_yaml(path)
    provs = cfg.get("providers") or []
    if isinstance(provs, dict):
        provs = list(provs.values())
    prov = next((p for p in provs if p.get("id") == PROVIDER_ID), None)
    if not prov:
        raise RuntimeError(f"provider {PROVIDER_ID} not configured in {path}")
    key = prov.get("api_key") or os.environ.get("KIMI_CODE_API_KEY") or ""
    endpoint = (prov.get("endpoint") or "https://api.kimi.com/coding/v1").rstrip("/")
    if not key:
        raise RuntimeError(f"provider {PROVIDER_ID} has no api_key in {path} and KIMI_CODE_API_KEY is unset")
    return {
        "cfg_path": path,
        "cfg_sha256": sha256_file(path),
        "endpoint": endpoint,
        "api_key": key,
        "models": cfg.get("models") or [],
        "provider_name": prov.get("name") or PROVIDER_NAME,
    }


def http_request_json_or_sse(method, url, key, body=None, timeout=30, sse=False):
    headers = {"Authorization": f"Bearer {key}", "Accept": "application/json"}
    data = None
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    t0 = time.monotonic()
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            status = resp.getcode()
            if not sse:
                raw = resp.read().decode("utf-8", "replace")
                obj = json.loads(raw) if raw.strip() else {}
                return {"status": status, "json": obj, "elapsed_ms": int((time.monotonic() - t0) * 1000)}
            model_echoes = set()
            content_chars = 0
            reasoning_chars = 0
            finish_reasons = set()
            usage = None
            while True:
                line = resp.readline()
                if not line:
                    break
                s = line.decode("utf-8", "replace").strip()
                if not s.startswith("data:"):
                    continue
                payload = s[5:].strip()
                if payload == "[DONE]":
                    break
                try:
                    obj = json.loads(payload)
                except json.JSONDecodeError:
                    continue
                if obj.get("model"):
                    model_echoes.add(obj["model"])
                if obj.get("usage"):
                    usage = {k: v for k, v in obj["usage"].items() if isinstance(v, int)}
                for ch in obj.get("choices") or []:
                    if ch.get("finish_reason"):
                        finish_reasons.add(ch["finish_reason"])
                    d = ch.get("delta") or {}
                    if d.get("content"):
                        content_chars += len(d["content"])
                    if d.get("reasoning_content"):
                        reasoning_chars += len(d["reasoning_content"])
            return {
                "status": status,
                "model_echoes": sorted(model_echoes),
                "content_chars": content_chars,
                "reasoning_chars": reasoning_chars,
                "finish_reasons": sorted(finish_reasons),
                "usage": usage or {},
                "elapsed_ms": int((time.monotonic() - t0) * 1000),
            }
    except urllib.error.HTTPError as exc:
        raw_err = exc.read().decode("utf-8", "replace")[:1200]
        return {
            "status": exc.code,
            "error": redact(raw_err, key)[:400],
            "elapsed_ms": int((time.monotonic() - t0) * 1000),
        }
    except Exception as exc:  # timeout / TLS / network — report exact class and redacted message
        return {
            "status": 0,
            "error": redact(f"{type(exc).__name__}: {exc}", key)[:400],
            "elapsed_ms": int((time.monotonic() - t0) * 1000),
        }


def find_configured_id(models, provider_id, wire_name):
    matches = [
        m["id"] for m in models
        if m.get("provider") == provider_id and m.get("model") == wire_name and m.get("id")
    ]
    if not matches:
        raise RuntimeError(f"no configured model id for provider={provider_id} wire model={wire_name}")
    matches = sorted(set(matches))
    return matches[0]


def preflight_one(endpoint, key, cfg_id, wire_model, thinking):
    wire_effort = WIRE_THINKING_EFFORT[thinking]
    body = {
        "model": wire_model,
        "messages": [{"role": "user", "content": "Reply with the single word OK."}],
        "max_tokens": 8192,
        "stream": True,
    }
    if wire_effort:
        body["reasoning_effort"] = wire_effort
    res = http_request_json_or_sse("POST", f"{endpoint}/chat/completions", key, body=body, timeout=120, sse=True)
    ok = (
        res.get("status") == 200
        and wire_model in (res.get("model_echoes") or [])
        and res.get("content_chars", 0) > 0
        and "stop" in (res.get("finish_reasons") or [])
    )
    entry = {
        "configured_model_id": cfg_id,
        "wire_model": wire_model,
        "configured_thinking": thinking,
        "wire_reasoning_effort": wire_effort,
        "http_status": res.get("status"),
        "model_echoes": res.get("model_echoes"),
        "finish_reasons": res.get("finish_reasons"),
        "content_chars": res.get("content_chars"),
        "reasoning_chars": res.get("reasoning_chars"),
        "usage": res.get("usage"),
        "elapsed_ms": res.get("elapsed_ms"),
        "error": res.get("error"),
        "ok": ok,
    }
    return entry


def make_objective(token):
    if not re.fullmatch(r"[a-z0-9]{6,32}", token):
        raise ValueError(f"token must be lowercase alphanumeric 6..32 chars, got {token!r}")
    filename = f"kimi-template-e2e-{token}.txt"
    content_str = f"KIMI_TEMPLATE_OK_{token}"
    objective = (
        f"Call the delegate tool exactly once with role worker. In the task argument for worker, "
        f"instruct worker to use the write tool to create a file named {filename} in the project root "
        f"containing exactly {content_str} with no trailing newline and no other text, and to check the "
        f"write succeeded. Do not write, create, or edit any file yourself as orchestrator; only worker "
        f"may create the file. Do not delegate to any other role, do not call delegate a second time, and "
        f"do not call rework or ask_user. After worker returns its result, reply with a short one-sentence "
        f"synthesis confirming worker wrote {filename}."
    )
    return filename, content_str.encode("utf-8"), objective


def build_home_config(endpoint, ids, preseed_template_id=None):
    def model_entry(cfg_id, wire_name, think):
        return {
            "id": cfg_id,
            "name": wire_name,
            "provider": PROVIDER_ID,
            "model": wire_name,
            "thinking_level": think,
            "max_tokens": 32768,
            "context_window": 0,
        }

    roles = {
        "orchestrator": {
            "model": ids["orchestrator"],
            "provider": PROVIDER_ID,
            "thinking_level": ORCH_THINKING,
            "allowed_tools": ORCH_ALLOWED_TOOLS,
        },
        "worker": {
            "model": ids["worker"],
            "provider": PROVIDER_ID,
            "thinking_level": WORKER_THINKING,
            "allowed_tools": WORKER_ALLOWED_TOOLS,
        },
    }
    orch_cfg = {
        "defaults": {"topology": "hub", "run_timeout": "20m", "activity_timeout": "10m"},
    }
    if preseed_template_id:
        orch_cfg["templates"] = {
            preseed_template_id: {"topology": "hub", "roles": roles},
        }
    return {
        "active_provider": PROVIDER_ID,
        "active_model": ids["session"],
        "providers": [{
            "id": PROVIDER_ID,
            "name": PROVIDER_NAME,
            "endpoint": endpoint,
            "preferred": True,
        }],
        "models": [
            model_entry(ids["session"], SESSION_WIRE, SESSION_THINKING),
            model_entry(ids["orchestrator"], ORCH_WIRE, ORCH_THINKING),
            model_entry(ids["worker"], WORKER_WIRE, WORKER_THINKING),
        ],
        "orchestrator": orch_cfg,
    }


def build_project_config(ids):
    return {
        "active_provider": PROVIDER_ID,
        "active_model": ids["session"],
        "execution": {"mode": "yolo"},
        "mode": {"defaults": {"coder": "yolo"}},
        "memory": {"enabled": False},
        "telegram": {"enabled": False},
        "thinking_levels": {"default": "off", "main_agent": "off"},
    }


def write_isolated_configs(home_dir, proj_dir, endpoint, ids, preseed_template_id=None):
    home_cfg_path = os.path.join(home_dir, ".goa", "config.yaml")
    proj_cfg_path = os.path.join(proj_dir, ".goa", "config.yaml")
    home_cfg = build_home_config(endpoint, ids, preseed_template_id)
    proj_cfg = build_project_config(ids)
    write_yaml_json(home_cfg_path, home_cfg)
    write_yaml_json(proj_cfg_path, proj_cfg)
    os.makedirs(home_dir, exist_ok=True)
    os.makedirs(proj_dir, exist_ok=True)
    return home_cfg_path, proj_cfg_path


def cmd_setup(args):
    root = os.path.abspath(args.root)
    os.makedirs(root, exist_ok=True)
    real = load_real_kimi(args.real_cfg)
    key = real["api_key"]
    endpoint = real["endpoint"]

    catalog = http_request_json_or_sse("GET", f"{endpoint}/models", key, timeout=25)
    if catalog.get("status") != 200:
        raise RuntimeError(f"GET /models failed HTTP {catalog.get('status')}: {catalog.get('error')}")
    data = catalog["json"].get("data") or catalog["json"].get("models") or []
    wire_list = sorted({m.get("id") for m in data if m.get("id")})
    for w in (ORCH_WIRE, WORKER_WIRE, SESSION_WIRE):
        if w not in wire_list:
            raise RuntimeError(f"wire model {w} missing from provider /models list")

    ids = {
        "orchestrator": find_configured_id(real["models"], PROVIDER_ID, ORCH_WIRE),
        "worker": find_configured_id(real["models"], PROVIDER_ID, WORKER_WIRE),
        "session": find_configured_id(real["models"], PROVIDER_ID, SESSION_WIRE),
    }
    # §13.1.11: third active session model must differ from both role models.
    if ids["session"] in (ids["orchestrator"], ids["worker"]):
        raise RuntimeError(f"session model {ids['session']} collides with role model {ids}")

    preflights = [
        preflight_one(endpoint, key, ids["orchestrator"], ORCH_WIRE, ORCH_THINKING),
        preflight_one(endpoint, key, ids["worker"], WORKER_WIRE, WORKER_THINKING),
        preflight_one(endpoint, key, ids["session"], SESSION_WIRE, SESSION_THINKING),
    ]

    template_id = args.template_id
    preseed = bool(int(args.preseed))
    if preseed and not template_id:
        raise RuntimeError("preseed=1 requires non-empty template_id")

    home_dir = os.path.join(root, "home")
    proj_dir = os.path.join(root, "proj")
    os_home_dir = os.path.join(root, "os_home")
    for d in (os.path.join(home_dir, ".goa"), os.path.join(proj_dir, ".goa"), os_home_dir):
        os.makedirs(d, exist_ok=True)

    home_cfg_path, proj_cfg_path = write_isolated_configs(
        home_dir, proj_dir, endpoint, ids, template_id if preseed else None,
    )

    token = args.token or hashlib.sha256(os.urandom(32)).hexdigest()[:12]
    filename, content_bytes, objective = make_objective(token)
    b64 = base64.b64encode(content_bytes).decode("ascii")

    diag = {
        "provider_id": PROVIDER_ID,
        "provider_name": real["provider_name"],
        "endpoint_host": endpoint.split("//", 1)[-1].split("/")[0],
        "configured_model_ids": ids,
        "wire_model_names": {
            "orchestrator": ORCH_WIRE,
            "worker": WORKER_WIRE,
            "session": SESSION_WIRE,
        },
        "thinking_levels": {
            "orchestrator": ORCH_THINKING,
            "worker": WORKER_THINKING,
            "session": SESSION_THINKING,
        },
        "kimi_wire_thinking_note": (
            "Goa kimi-code variant thinking_level_map maps canonical xhigh -> wire reasoning_effort=max; "
            "off omits reasoning_effort for thinking_format openai. Role thinking_level=xhigh and "
            "agent_started payload.thinking=xhigh report configured canonical level."
        ),
        "provider_wire_models_count": len(wire_list),
        "required_wire_models_present": all(w in wire_list for w in (ORCH_WIRE, WORKER_WIRE, SESSION_WIRE)),
        "preflights": preflights,
        "template_id": template_id,
        "preseeded": preseed,
        "active_session_model": ids["session"],
        "real_home_config_sha256_before": real["cfg_sha256"],
    }
    with open(os.path.join(root, "diagnostics.json"), "w", encoding="utf-8") as f:
        json.dump(diag, f, indent=2, sort_keys=True)

    params = {
        "root": root,
        "home_dir": home_dir,
        "proj_dir": proj_dir,
        "os_home_dir": os_home_dir,
        "home_cfg_path": home_cfg_path,
        "proj_cfg_path": proj_cfg_path,
        "endpoint": endpoint,
        "provider_id": PROVIDER_ID,
        "template_id": template_id,
        "orch_model": ids["orchestrator"],
        "worker_model": ids["worker"],
        "session_model": ids["session"],
        "orch_wire": ORCH_WIRE,
        "worker_wire": WORKER_WIRE,
        "session_wire": SESSION_WIRE,
        "orch_thinking": ORCH_THINKING,
        "worker_thinking": WORKER_THINKING,
        "orch_allowed_tools": ORCH_ALLOWED_TOOLS,
        "worker_allowed_tools": WORKER_ALLOWED_TOOLS,
        "token": token,
        "filename": filename,
        "content_b64": b64,
        "objective": objective,
        "real_user_cfg_path": real["cfg_path"],
        "real_user_cfg_sha256_before": real["cfg_sha256"],
    }
    with open(os.path.join(root, "run_params.json"), "w", encoding="utf-8") as f:
        json.dump(params, f, indent=2, sort_keys=True)

    failed_pf = [p for p in preflights if not p["ok"]]
    if failed_pf:
        print(json.dumps({"setup_ok": False, "preflight_failures": failed_pf}), flush=True)
        return 1
    print(json.dumps({
        "setup_ok": True,
        "template_id": template_id,
        "preseeded": preseed,
        "configured_model_ids": ids,
        "wire_model_names": diag["wire_model_names"],
        "token": token,
    }), flush=True)
    return 0


def load_params(root):
    with open(os.path.join(root, "run_params.json"), "r", encoding="utf-8") as f:
        return json.load(f)


def load_events_file(path):
    out = []
    with open(path, "r", encoding="utf-8", errors="replace") as f:
        for line in f:
            line = line.strip()
            if not line:
                continue
            try:
                ev = json.loads(line)
                if isinstance(ev, dict):
                    out.append(ev)
            except json.JSONDecodeError:
                continue
    return out


def find_run_events_paths(proj_dir):
    base = os.path.join(proj_dir, ".goa", "orchestrator")
    paths = []
    if not os.path.isdir(base):
        return paths
    for entry in sorted(os.listdir(base)):
        p = os.path.join(base, entry, "events.jsonl")
        if os.path.isfile(p):
            paths.append(p)
    return paths


def collect_failure_details(root, params, extra_note="", key=""):
    runs_dir = os.path.join(params["proj_dir"], ".goa", "orchestrator")
    runs = []
    for p in find_run_events_paths(params["proj_dir"]):
        evs = load_events_file(p)
        started = [e for e in evs if e.get("type") == "run_started"]
        fins = [e.get("payload") for e in evs if e.get("type") == "run_finished"]
        afins = [
            {"role": e.get("role"), "model": e.get("model"),
             "outcome": (e.get("payload") or {}).get("outcome"),
             "error": (e.get("payload") or {}).get("error"),
             "text": str((e.get("payload") or {}).get("text") or "")[:300]}
            for e in evs if e.get("type") == "agent_finished"
        ]
        failed_tools = [
            {"role": e.get("role"),
             "call_id": (e.get("payload") or {}).get("call_id"),
             "text": str((e.get("payload") or {}).get("text") or "")[:400]}
            for e in evs if e.get("type") == "agent_tool_result" and (e.get("payload") or {}).get("ok") is False
        ]
        agent_starts = [
            {"role": e.get("role"), "model": e.get("model"),
             "provider": (e.get("payload") or {}).get("provider"),
             "thinking": (e.get("payload") or {}).get("thinking")}
            for e in evs if e.get("type") == "agent_started"
        ]
        runs.append({
            "events_path": p,
            "objectives": [(e.get("payload") or {}).get("objective", "")[:120] for e in started],
            "agent_starts": agent_starts,
            "agent_finished": afins,
            "run_finished_payloads": fins,
            "failed_tool_results": failed_tools,
        })
    log_tails = {}
    for name in ("ptydrive.err", "ptydrive.out", "webui.log"):
        lp = os.path.join(root, name)
        if os.path.isfile(lp):
            with open(lp, "r", encoding="utf-8", errors="replace") as f:
                log_tails[name] = f.read()[-2500:]
    doc = {
        "note": extra_note,
        "expected_objective": params["objective"],
        "runs_dir_exists": os.path.isdir(runs_dir),
        "runs": runs,
        "log_tails": log_tails,
    }
    blob = redact(json.dumps(doc, indent=2, default=str), key)
    out_path = os.path.join(root, "failure_details.json")
    with open(out_path, "w", encoding="utf-8") as f:
        f.write(blob)
    return out_path


def cmd_verify(args):
    root = os.path.abspath(args.root)
    params = load_params(root)
    key = os.environ.get("KIMI_CODE_API_KEY") or ""
    if not key:
        try:
            key = load_real_kimi(params["real_user_cfg_path"])["api_key"]
        except Exception:
            key = ""
    runs_dir = os.path.join(params["proj_dir"], ".goa", "orchestrator")
    artifact = os.path.join(params["proj_dir"], params["filename"])
    ev_copy = os.path.join(root, "events.jsonl")
    rep_path = os.path.join(root, "report.json")

    cmd = [
        sys.executable,
        os.path.join(os.path.dirname(os.path.abspath(__file__)), "verify_run.py"),
        "--runs-dir", runs_dir,
        "--objective", params["objective"],
        "--template", params["template_id"],
        "--provider", params["provider_id"],
        "--orch-model", params["orch_model"],
        "--orch-thinking", params["orch_thinking"],
        "--worker-model", params["worker_model"],
        "--worker-thinking", params["worker_thinking"],
        "--forbid-model", params["session_model"],
        "--forbid-model", params["session_wire"],
        "--artifact", artifact,
        "--expect-b64", params["content_b64"],
        "--copy-events-to", ev_copy,
        "--report-json", rep_path,
    ]
    proc = subprocess.run(cmd, capture_output=True, text=True, timeout=60)
    with open(os.path.join(root, "verify_stdout.txt"), "w", encoding="utf-8") as f:
        f.write(proc.stdout)
    with open(os.path.join(root, "verify_stderr.txt"), "w", encoding="utf-8") as f:
        f.write(redact(proc.stderr, key))

    extra_errors = []
    extra = {}
    try:
        if proc.returncode != 0:
            extra_errors.append("verify_run.py: " + redact(proc.stderr.strip(), key)[:500])
        expected_raw = base64.b64decode(params["content_b64"])
        actual_raw = open(artifact, "rb").read()
        if actual_raw != expected_raw:
            extra_errors.append(f"independent artifact bytes mismatch: got {actual_raw!r}")
        shutil.copyfile(artifact, os.path.join(root, params["filename"]))
        extra["artifact_bytes_exact"] = actual_raw == expected_raw
        extra["artifact_len"] = len(actual_raw)

        txt_files = sorted(f for f in os.listdir(params["proj_dir"]) if f.endswith(".txt"))
        extra["project_txt_files"] = txt_files
        if txt_files != [params["filename"]]:
            extra_errors.append(f"unexpected extra .txt files in project root: {txt_files}")

        events = load_events_file(ev_copy) if os.path.exists(ev_copy) else []
        if events:
            rc = next(((e.get("payload") or {}).get("resolved_config") for e in events if e.get("type") == "run_started"), {}) or {}
            roles_cfg = rc.get("roles") or {}
            ot = set((roles_cfg.get("orchestrator") or {}).get("allowed_tools") or [])
            wt = set((roles_cfg.get("worker") or {}).get("allowed_tools") or [])
            extra["resolved_allowed_tools"] = {"orchestrator": sorted(ot), "worker": sorted(wt)}
            if ot != set(params["orch_allowed_tools"]) or wt != set(params["worker_allowed_tools"]):
                extra_errors.append(f"resolved allowed_tools mismatch: {extra['resolved_allowed_tools']}")

            calls = [
                e for e in events
                if e.get("type") == "agent_tool_call" and not (e.get("payload") or {}).get("is_delta", False)
            ]
            by_role_tool = {}
            for c in calls:
                by_role_tool.setdefault(c.get("role"), []).append((c.get("payload") or {}).get("tool"))
            extra["tool_calls_by_role"] = by_role_tool
            mut = {"write", "edit", "bash", "apply_patch", "str_replace"}
            o_mut = [t for t in by_role_tool.get("orchestrator", []) if t in mut]
            extra["orchestrator_file_mutating_calls"] = o_mut
            if o_mut:
                extra_errors.append(f"orchestrator called file-mutating tools: {o_mut}")

            last_worker_fin_seq = max(
                (e.get("seq", 0) for e in events
                 if e.get("type") == "agent_finished" and e.get("role") == "worker"),
                default=0,
            )
            synth_after = [
                (e.get("payload") or {}).get("text", "")
                for e in events
                if e.get("type") == "agent_finished" and e.get("role") == "orchestrator"
                and e.get("seq", 0) > last_worker_fin_seq
            ]
            worker_msgs = [
                e for e in events if e.get("type") == "agent_message" and e.get("role") == "worker"
            ]
            extra["worker_message_events"] = len(worker_msgs)
            extra["orchestrator_synthesis_preview"] = [s[:240] for s in synth_after[-1:]]
            extra["orchestrator_has_synthesis_text"] = (
                last_worker_fin_seq > 0 and any(s.strip() for s in synth_after)
            )
            if not extra["orchestrator_has_synthesis_text"]:
                extra_errors.append("orchestrator produced no non-empty agent_finished text after worker completion")

        sha_now = sha256_file(params["real_user_cfg_path"])
        extra["real_home_config_unchanged"] = sha_now == params["real_user_cfg_sha256_before"]
        if not extra["real_home_config_unchanged"]:
            extra_errors.append("real user ~/.goa/config.yaml sha256 changed during run")
    except Exception as exc:
        extra_errors.append(f"post-verify check exception: {type(exc).__name__}: {redact(exc, key)}")

    extra["verify_run_rc"] = proc.returncode
    extra["ok"] = not extra_errors
    extra["errors"] = extra_errors
    with open(os.path.join(root, "evidence_summary.json"), "w", encoding="utf-8") as f:
        json.dump(extra, f, indent=2, default=str)

    # Enrich diagnostics.json with durable event bindings (configured ID + wire echo diagnostics together).
    diag_path = os.path.join(root, "diagnostics.json")
    if os.path.exists(diag_path):
        with open(diag_path, "r", encoding="utf-8") as f:
            diag = json.load(f)
        diag["verified"] = extra
        diag["real_home_config_sha256_after"] = sha256_file(params["real_user_cfg_path"])
        diag["real_home_config_unchanged"] = diag["real_home_config_sha256_after"] == params["real_user_cfg_sha256_before"]
        with open(diag_path, "w", encoding="utf-8") as f:
            json.dump(diag, f, indent=2, sort_keys=True)

    if extra_errors:
        fpath = collect_failure_details(root, params, extra_note="; ".join(extra_errors), key=key)
        print(f"FAIL {redact('; '.join(extra_errors), key)} (details: {fpath})", file=sys.stderr, flush=True)
        return 1
    print("PASS " + json.dumps(extra, default=str)[:600], flush=True)
    return 0


def _strip_ansi_text(text):
    # Strip CSI, ST/BEL-terminated OSC and APC control strings, and charset shifts.
    return re.sub(
        r"\x1b\[[0-9;?<>=!]*[a-zA-Z]"
        r"|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)"
        r"|\x1b_[^\x07\x1b]*(?:\x07|\x1b\\)"
        r"|\x1b[()][0-9A-Z]"
        r"|\x1b[=>]"
        r"|\r",
        "",
        text,
    )


def _feed_vt_frames(raw, o_start, w_start, o_think, w_think, o_foot, w_foot):
    """Feed a PTY byte log through one VT screen at complete sync-frame boundaries.

    Splitting strictly on complete ``ESC[?2026l`` terminators never splits a CSI
    sequence or a UTF-8 codepoint, so cumulative feeds equal feeding all at once
    while letting us snapshot the exact screen at each lifecycle phase:
    - start_cards: pre-completion frame showing both role start cards together
    - footer_stats: pre-completion frame (after start) showing both role footer
      lines with their configured model and thinking level
    - roles_detail: post-completion read-only template detail frame showing both
      role/model/thinking summary rows
    - final: screen at end of PTY capture
    """
    from vtscreen import Screen

    boundary = b"\x1b[?2026l"
    parts = raw.split(boundary)
    pieces = [p + boundary for p in parts[:-1]]
    if parts[-1]:
        pieces.append(parts[-1])

    scr = Screen(200, 50)
    start_cards = ""
    footer_stats = ""
    roles_detail = ""
    roles_fallback = ""
    seen_start = False
    seen_run_finished = False
    offsets = {}
    present = {"start_cards": False, "footer_stats": False, "roles_detail": False}
    pos = 0
    fin_re = re.compile(r"orchestration[^\n]* finished")

    for piece in pieces:
        pos += len(piece)
        scr.feed(piece.decode("utf-8", "replace"))
        vt = scr.text()
        if not seen_run_finished and fin_re.search(vt):
            seen_run_finished = True

        if re.search(o_start, vt) and re.search(w_start, vt):
            seen_start = True
            if not seen_run_finished or not present["start_cards"]:
                start_cards = vt
                present["start_cards"] = True
                offsets["start_cards"] = pos

        if seen_start and not seen_run_finished and re.search(o_foot, vt) and re.search(w_foot, vt):
            footer_stats = vt
            present["footer_stats"] = True
            offsets["footer_stats"] = pos

        if seen_run_finished:
            if "Role:" in vt:
                roles_fallback = vt
                offsets["roles_fallback"] = pos
            if re.search(o_think, vt) and re.search(w_think, vt):
                roles_detail = vt
                present["roles_detail"] = True
                offsets["roles_detail"] = pos

    if not roles_detail and roles_fallback:
        roles_detail = roles_fallback

    return {
        "start_cards": start_cards,
        "footer_stats": footer_stats,
        "roles_detail": roles_detail,
        "final": scr.text(),
        "offsets": offsets,
        "present": present,
    }


def cmd_assert_tui_rendered(args):
    root = os.path.abspath(args.root)
    params = load_params(root)
    raw_path = os.path.join(root, "pty.raw")
    with open(raw_path, "rb") as f:
        raw = f.read()
    s = _strip_ansi_text(raw.decode("utf-8", "replace"))
    with open(os.path.join(root, "pty.stripped.txt"), "w", encoding="utf-8") as f:
        f.write(s)

    om, wm, sm = params["orch_model"], params["worker_model"], params["session_model"]
    pid = re.escape(params["provider_id"])
    oth, wth = params["orch_thinking"], params["worker_thinking"]

    o_start = rf"orchestrator\s*\({re.escape(om)}\)\s*started"
    w_start = rf"worker\s*\({re.escape(wm)}\)\s*started"
    o_think = rf"Role:\s*orchestrator[^\n]{{0,200}}{pid}/{re.escape(om)}[^\n]{{0,40}}{re.escape(oth)}"
    w_think = rf"Role:\s*worker[^\n]{{0,200}}{pid}/{re.escape(wm)}[^\n]{{0,40}}{re.escape(wth)}"
    o_foot = rf"Orchestrator:[^\n]{{0,200}}{re.escape(om)}[^\n]{{0,40}}{re.escape(oth)}"
    w_foot = rf"Worker:[^\n]{{0,200}}{re.escape(wm)}[^\n]{{0,40}}{re.escape(wth)}"

    frames = _feed_vt_frames(raw, o_start, w_start, o_think, w_think, o_foot, w_foot)
    vt_start = frames["start_cards"]
    vt_foot = frames["footer_stats"]
    vt_roles = frames["roles_detail"]
    vt_final = frames["final"]

    for fname, content in (
        ("screen_start_cards.txt", vt_start),
        ("screen_footer_stats.txt", vt_foot),
        ("screen_template_roles.txt", vt_roles),
        ("screen_final.txt", vt_final),
    ):
        with open(os.path.join(root, fname), "w", encoding="utf-8") as f:
            f.write(content + "\n")

    checks = {
        "rendered_orchestrator_start_card_model": bool(re.search(o_start, s)),
        "rendered_worker_start_card_model": bool(re.search(w_start, s)),
        "vt_orchestrator_start_card": bool(re.search(o_start, vt_start)),
        "vt_worker_start_card": bool(re.search(w_start, vt_start)),
        "rendered_orchestrator_role_model_thinking": bool(re.search(o_think, s)),
        "rendered_worker_role_model_thinking": bool(re.search(w_think, s)),
        "vt_orchestrator_role_model_thinking": bool(re.search(o_think, vt_roles)),
        "vt_worker_role_model_thinking": bool(re.search(w_think, vt_roles)),
        "vt_footer_orchestrator_model_thinking": bool(re.search(o_foot, vt_foot)),
        "vt_footer_worker_model_thinking": bool(re.search(w_foot, vt_foot)),
        "rendered_active_session_model_not_a_role": (
            re.search(rf"{re.escape(sm)}\)\s*started", s) is None
            and re.search(rf"{re.escape(sm)}\)\s*started", vt_final) is None
        ),
        "vt_active_session_model_in_status_bar": (
            f"({params['provider_id']}) {sm}" in vt_final and f"({params['provider_id']}) {sm}" in vt_roles
        ),
    }
    info = dict(checks)
    info["orch_model"] = om
    info["worker_model"] = wm
    info["session_model"] = sm
    info["orch_thinking"] = params["orch_thinking"]
    info["worker_thinking"] = params["worker_thinking"]
    info["role_screen_snapshot_found"] = frames["present"]["roles_detail"]
    info["snapshot_offsets"] = frames["offsets"]
    info["snapshots_present"] = frames["present"]
    info["ok"] = all(checks.values())
    with open(os.path.join(root, "tui_rendered_checks.json"), "w", encoding="utf-8") as f:
        json.dump(info, f, indent=2)
    print(json.dumps(info), flush=True)
    return 0 if info["ok"] else 1


def _find_api_key_keys(obj):
    found = []
    if isinstance(obj, dict):
        for k, v in obj.items():
            if str(k).lower() in ("api_key", "apikey"):
                found.append(str(k))
            found.extend(_find_api_key_keys(v))
    elif isinstance(obj, list):
        for v in obj:
            found.extend(_find_api_key_keys(v))
    return found


def cmd_scan_credentials(args):
    root = os.path.abspath(args.root)
    params = load_params(root)
    key = os.environ.get("KIMI_CODE_API_KEY") or ""
    if not key:
        key = load_real_kimi(params["real_user_cfg_path"])["api_key"]
    needle = key.encode("utf-8")
    hits = []
    scanned = 0
    for dirpath, _, filenames in os.walk(root):
        for fn in filenames:
            p = os.path.join(dirpath, fn)
            if os.path.islink(p) or not os.path.isfile(p):
                continue
            with open(p, "rb") as f:
                data = f.read()
            scanned += 1
            if needle in data:
                hits.append(os.path.relpath(p, root))
    home_keys = _find_api_key_keys(read_yaml(params["home_cfg_path"]))
    proj_keys = _find_api_key_keys(read_yaml(params["proj_cfg_path"]))
    user_sha_now = sha256_file(params["real_user_cfg_path"])
    result = {
        "files_scanned": scanned,
        "files_containing_api_key": hits,
        "isolated_home_config_api_key_fields": home_keys,
        "isolated_project_config_api_key_fields": proj_keys,
        "real_user_config_unchanged": user_sha_now == params["real_user_cfg_sha256_before"],
    }
    ok = not hits and not home_keys and not proj_keys and result["real_user_config_unchanged"]
    result["ok"] = ok
    print(json.dumps(result), flush=True)
    return 0 if ok else 1


def main():
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="cmd", required=True)

    s = sub.add_parser("setup")
    s.add_argument("--root", required=True)
    s.add_argument("--template-id", default="")
    s.add_argument("--preseed", default="1")
    s.add_argument("--token", default="")
    s.add_argument("--real-cfg", default="")
    s.set_defaults(fn=cmd_setup)

    v = sub.add_parser("verify")
    v.add_argument("--root", required=True)
    v.set_defaults(fn=cmd_verify)

    t = sub.add_parser("assert-tui-rendered")
    t.add_argument("--root", required=True)
    t.set_defaults(fn=cmd_assert_tui_rendered)

    c = sub.add_parser("scan-credentials")
    c.add_argument("--root", required=True)
    c.set_defaults(fn=cmd_scan_credentials)

    args = ap.parse_args()
    try:
        return args.fn(args)
    except Exception as exc:
        print(f"ERROR {args.cmd}: {type(exc).__name__}: {redact(exc)}", file=sys.stderr, flush=True)
        return 1


if __name__ == "__main__":
    sys.exit(main())
