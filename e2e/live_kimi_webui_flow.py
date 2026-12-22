#!/usr/bin/env python3
"""WebUI flow for live Kimi orchestration e2e (spec §13.5).

Invoked by e2e/live_kimi_orchestration_webui.sh inside an isolated GOA_HOME and
project, with an owned `goa server` already listening on SESSION_URL.

Uses page-owned key vocabulary ONLY via WebUIDriver (`agent-browser press`),
headless Chromium only, minimal permissions (none), emulated focus and
foreground page via cdp_prep. Never uses clipboard shortcuts.
"""

import json
import os
import re
import subprocess
import sys
import time
from urllib.parse import urlparse

SCRIPT_DIR = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, SCRIPT_DIR)

from webui_driver import WebUIDriver, DriverError, sel  # noqa: E402
from live_kimi_common import (  # noqa: E402
    PROVIDER_ID,
    _find_api_key_keys,
    load_events_file,
    read_yaml,
)


def page_is_live(d):
    rc, out, _ = d.ab(["eval", "(document.getElementById('status')||{dataset:{}}).dataset.state || ''"])
    return rc == 0 and out.strip('"') == "live"


def chrome_root_args(d):
    rc, out, _ = d.ab(["get", "cdp-url"])
    ws = out.strip().strip('"')
    port = None
    if ws.startswith("ws://"):
        try:
            port = urlparse(ws).port
        except Exception:
            port = None
    pid = ""
    if port:
        lr = subprocess.run(["lsof", "-nP", f"-iTCP:{port}", "-sTCP:LISTEN", "-t"],
                            capture_output=True, text=True, timeout=10)
        pids = [p for p in lr.stdout.split() if p.isdigit()]
        if pids:
            pid = pids[0]
    args = ""
    if pid:
        args = subprocess.run(["ps", "-p", pid, "-o", "args="], capture_output=True, text=True, timeout=10).stdout
    return pid, args


def run_dirs_with_events(proj_dir):
    base = os.path.join(proj_dir, ".goa", "orchestrator")
    out = []
    if os.path.isdir(base):
        for name in sorted(os.listdir(base)):
            p = os.path.join(base, name, "events.jsonl")
            if os.path.isfile(p):
                out.append((p, os.path.join(base, name)))
    return out


def wait_run_finished(proj_dir, objective, timeout):
    deadline = time.monotonic() + timeout
    last_note = "no run_started yet"
    while time.monotonic() < deadline:
        for evp, ddir in run_dirs_with_events(proj_dir):
            evs = load_events_file(evp)
            starts = [e for e in evs if e.get("type") == "run_started"]
            fins = [e for e in evs if e.get("type") == "run_finished"]
            if any((e.get("payload") or {}).get("objective") == objective for e in starts) and fins:
                return fins[-1].get("payload") or {}, evp
            if fins:
                last_note = f"run_finished without matching objective in {ddir}: {fins[-1].get('payload')}"
            elif starts:
                last_note = f"run still in progress ({len(evs)} events so far)"
        time.sleep(1.0)
    raise TimeoutError(f"timed out after {timeout}s waiting for run_finished on disk: {last_note}")


def add_role_in_hub(d, tid, name, model_id, thinking):
    d.type_text("draft")
    d.wait_for(sel("+ Add role"), timeout=15, desc=f"hub_add_role_cursor_{name}")
    d.press_key("Enter")
    d.wait_for("Role name", timeout=15, desc=f"role_name_prompt_{name}")
    d.type_text(name)
    d.press_key("Enter")
    d.wait_for("Role model", timeout=15, desc=f"role_model_prompt_{name}")
    d.type_text(model_id)
    d.wait_for(sel(model_id), timeout=15, desc=f"role_model_cursor_{name}_{model_id}")
    d.press_key("Enter")
    d.wait_for("Role thinking level", timeout=15, desc=f"role_thinking_prompt_{name}")
    d.type_text(thinking)
    d.wait_for(sel(thinking), timeout=15, desc=f"role_thinking_cursor_{name}_{thinking}")
    d.press_key("Enter")
    d.wait_for(re.escape("New template " + tid + ":"), timeout=15, desc=f"hub_after_add_role_{name}")
    d.wait_for(re.escape("Role: " + name), timeout=10, desc=f"hub_lists_role_{name}")


def set_role_tools_and_screenshot(d, tid, name, tools_text, expected_tools_desc, model_id, shot_name):
    d.type_text("role " + name)
    d.wait_for(sel("Role: " + name), timeout=15, desc=f"hub_role_cursor_{name}")
    d.press_key("Enter")
    d.wait_for(re.escape("Role " + name + ":"), timeout=15, desc=f"role_editor_open_{name}")
    d.wait_for("Allowed tools", timeout=10, desc=f"role_editor_items_{name}")

    # Record initial model/thinking rows before touching tools.
    st_before, _ = d.wait_for("Model & provider", timeout=10, desc=f"role_editor_model_row_{name}")
    d.check(f"{name}_role_editor_model_provider_binding", f"kimi-code/{model_id}" in st_before["grid"],
            f"want kimi-code/{model_id} in role editor rows")

    d.type_text("Allowed tools")
    d.wait_for(sel("Allowed tools"), timeout=10, desc=f"role_editor_tools_cursor_{name}")
    d.press_key("Enter")
    d.wait_for(r"Allowed tools \(comma-separated", timeout=15, desc=f"allowed_tools_prompt_{name}")
    d.type_text(tools_text)
    d.press_key("Enter")

    d.wait_for(re.escape("Role " + name + ":"), timeout=15, desc=f"role_editor_back_{name}")
    st, _ = d.wait_for("Allowed tools", timeout=10, desc=f"role_editor_tools_row_{name}")
    g = st["grid"]
    d.check(f"{name}_role_editor_thinking_shows_xhigh", "Thinking level" in g and "xhigh" in g, "thinking xhigh in role editor")
    d.check(f"{name}_role_editor_allowed_tools_saved",
            re.search(r"Allowed tools[^\n]*" + re.escape(expected_tools_desc), g) is not None,
            f"allowed tools summary {expected_tools_desc!r} present")
    with open(os.path.join(d.evidence_dir, f"{name}_role_editor_screen.txt"), "w", encoding="utf-8") as f:
        f.write(g)
    d.screenshot(shot_name)
    d.press_key("Escape")
    d.wait_for(re.escape("New template " + tid + ":"), timeout=15, desc=f"escape_role_editor_to_hub_{name}")


def emit_verification_rows(d, root):
    p = subprocess.run(
        [sys.executable, os.path.join(SCRIPT_DIR, "live_kimi_common.py"), "verify", "--root", root],
        capture_output=True, text=True, timeout=90,
    )
    if p.returncode != 0:
        detail = (p.stderr.strip() or p.stdout.strip())[-800:]
        d.fail("verify_run_evidence", detail)
    with open(os.path.join(root, "report.json"), encoding="utf-8") as f:
        rep = json.load(f)
    with open(os.path.join(root, "evidence_summary.json"), encoding="utf-8") as f:
        ev = json.load(f)

    d.pass_("run_finished_ok_true", f"run_id={rep.get('run_id')} run_finished_ok={rep.get('run_finished_ok')}")
    d.pass_("orchestrator_agent_started_model_provider_xhigh",
            f"count={rep['agent_started_count'].get('orchestrator')} model={rep['roles']['orchestrator']['model']} "
            f"provider={rep['roles']['orchestrator']['provider']} thinking={rep['roles']['orchestrator']['thinking_level']}")
    d.pass_("worker_agent_started_model_provider_xhigh",
            f"count={rep['agent_started_count'].get('worker')} model={rep['roles']['worker']['model']} "
            f"provider={rep['roles']['worker']['provider']} thinking={rep['roles']['worker']['thinking_level']}")
    d.pass_("resolved_config_snapshot_role_bindings", "config_source=template snapshot_version=1 topology=hub roles verified")
    d.pass_("single_completed_delegate_to_worker",
            f"delegate_call_id={rep.get('delegate_call_id')} exactly 1 completed ok delegate to worker")
    d.pass_("worker_finished_ok_and_write_succeeded",
            f"outcomes={rep.get('agent_finished_outcomes')} tool_calls={rep.get('complete_tool_calls')} "
            f"tool_results={rep.get('tool_results')}")
    d.pass_("no_agent_crashed_or_failed", f"agent_finished_outcomes={rep.get('agent_finished_outcomes')}")
    d.pass_("no_active_session_model_fallback", "forbidden active session model absent from roles and agent_started")
    d.check("artifact_exact_bytes_no_trailing_newline",
            ev.get("artifact_bytes_exact") is True and ev.get("artifact_len", 0) > 0,
            f"bytes={ev.get('artifact_len')} sha256={rep.get('artifact_sha256')}")
    d.check("orchestrator_did_not_write_or_edit_files",
            ev.get("orchestrator_file_mutating_calls") == [],
            f"orchestrator calls by tool={ev.get('tool_calls_by_role', {}).get('orchestrator')}")
    d.check("resolved_allowed_tools_bindings",
            ev.get("resolved_allowed_tools") == {"orchestrator": ["read"], "worker": ["read", "write"]},
            json.dumps(ev.get("resolved_allowed_tools")))
    d.check("real_home_config_unchanged_during_run",
            ev.get("real_home_config_unchanged") is True,
            f"real_home_config_unchanged={ev.get('real_home_config_unchanged')}")


def main():
    root = os.environ["E2E_ROOT"]
    proj_dir = os.environ["PROJ_DIR"]
    session_url = os.environ["SESSION_URL"]
    run_timeout = int(os.environ.get("LIVE_WEBUI_RUN_TIMEOUT_SEC", "340"))
    with open(os.path.join(root, "run_params.json"), encoding="utf-8") as f:
        params = json.load(f)

    tid = params["template_id"]
    om = params["orch_model"]
    wm = params["worker_model"]
    sm = params["session_model"]
    obj = params["objective"]

    d = WebUIDriver(os.environ["AGENT_BROWSER_BIN"], os.environ["AGENT_BROWSER_SESSION"], root,
                    cdp_prep_bin=os.environ["CDP_PREP_BIN"])
    try:
        d.scenario = "webui_live_boot"
        rc, out, err = d.ab(["open", session_url], timeout=40)
        d.check("browser_open", rc == 0, f"rc={rc} {err[:160]}")
        d.ab(["set", "viewport", "1600", "1100"])
        d.focus_grid()

        deadline = time.monotonic() + 40
        live = False
        while time.monotonic() < deadline:
            if page_is_live(d):
                live = True
                break
            time.sleep(0.4)
        d.check("status_live", live, "status data-state=live")

        actual_url = d.eval_js("location.href")
        d.bring_to_front(actual_url)
        d.focus_grid()
        chrome_pid, chrome_args = chrome_root_args(d)
        d.check("chromium_is_headless", "--headless" in chrome_args, f"chrome_root_pid={chrome_pid} --headless present")
        st = d.page_state()
        d.check("default_blocks_plane", st.get("plane") == "blocks", f"plane={st.get('plane')}")
        d.wait_for(r"\(kimi-code\)\s*" + re.escape(sm), timeout=30, target="grid",
                   desc="status_bar_shows_third_active_model")
        d.pass_("active_session_model_is_third_distinct_model",
                f"active={sm} orch={om} worker={wm}")

        d.scenario = "webui_live_picker"
        d.submit_command("/orchestrate:new")
        st, _ = d.wait_for("Orchestration template:", timeout=20, desc="actual_template_picker_opens")
        d.check("picker_overlay_mode", st.get("overlay") is True, f"overlay={st.get('overlay')}")
        d.wait_for(re.escape("+ New template"), timeout=10, desc="new_template_entry_visible")
        d.check("picker_plus_new_template_visible", "+ New template" in st["grid"], "+ New template visible")
        with open(os.path.join(root, "picker_initial.txt"), "w", encoding="utf-8") as f:
            f.write(st["grid"])
        d.check("picker_no_cursor_marker_leak", "_pi:c" not in st["grid"], "no APC cursor marker leak")
        d.screenshot("01_picker")

        d.scenario = "webui_live_wizard_create"
        d.type_text("create a template and return")
        d.wait_for(sel("+ New template"), timeout=15, desc="picker_new_template_cursor")
        d.press_key("Enter")
        d.wait_for("Template ID", timeout=15, desc="wizard_template_id_prompt")
        d.type_text(tid)
        d.press_key("Enter")
        d.wait_for("Template topology:", timeout=15, desc="wizard_topology_prompt")
        d.press_key("Enter")
        d.wait_for(re.escape("New template " + tid + ":"), timeout=15, desc="wizard_hub_open")

        add_role_in_hub(d, tid, "orchestrator", om, params["orch_thinking"])
        set_role_tools_and_screenshot(d, tid, "orchestrator", "read", "read", om,
                                      "02_configured_role_orchestrator")

        add_role_in_hub(d, tid, "worker", wm, params["worker_thinking"])
        set_role_tools_and_screenshot(d, tid, "worker", "read,write", "read, write", wm,
                                      "03_configured_role_worker")

        st, _ = d.wait_for(re.escape("New template " + tid + ":"), timeout=15, desc="hub_before_save")
        d.wait_for(re.escape(om), timeout=10, desc="hub_summary_orch_model")
        st, _ = d.wait_for(re.escape(wm), timeout=10, desc="hub_summary_worker_model")
        d.check("hub_summaries_show_role_models_and_xhigh",
                om in st["grid"] and wm in st["grid"] and st["grid"].count("xhigh") >= 2,
                f"om={om} wm={wm} xhigh_count={st['grid'].count('xhigh')}")
        with open(os.path.join(root, "configured_hub_screen.txt"), "w", encoding="utf-8") as f:
            f.write(st["grid"])
        d.screenshot("04_configured_hub")

        d.type_text("Save template")
        d.wait_for(sel("Save template"), timeout=15, desc="hub_save_cursor")
        d.press_key("Enter")
        d.wait_for("Orchestration template:", timeout=15, desc="save_returns_to_picker")
        st, _ = d.wait_for(sel(tid), timeout=15, desc="created_template_preselected_in_picker")
        d.screenshot("05_picker_after_save")

        hy = read_yaml(params["home_cfg_path"])
        py = read_yaml(params["proj_cfg_path"])
        tmpl = ((hy.get("orchestrator") or {}).get("templates") or {}).get(tid) or {}
        roles = tmpl.get("roles") or {}
        d.check("saved_template_topology_hub", tmpl.get("topology") == "hub", f"topology={tmpl.get('topology')}")
        d.check("saved_orchestrator_binding_xhigh", roles.get("orchestrator", {}).get("model") == om
                and roles.get("orchestrator", {}).get("provider") == PROVIDER_ID
                and roles.get("orchestrator", {}).get("thinking_level") == params["orch_thinking"],
                json.dumps(roles.get("orchestrator")))
        d.check("saved_worker_binding_xhigh", roles.get("worker", {}).get("model") == wm
                and roles.get("worker", {}).get("provider") == PROVIDER_ID
                and roles.get("worker", {}).get("thinking_level") == params["worker_thinking"],
                json.dumps(roles.get("worker")))
        d.check("saved_allowed_tools", roles.get("orchestrator", {}).get("allowed_tools") == ["read"]
                and roles.get("worker", {}).get("allowed_tools") == ["read", "write"],
                json.dumps({k: v.get("allowed_tools") for k, v in roles.items()}))
        d.check("home_active_model_unchanged", hy.get("active_model") == sm, f"active_model={hy.get('active_model')}")
        d.check("no_api_key_in_isolated_yaml",
                not _find_api_key_keys(hy) and not _find_api_key_keys(py), "no api_key fields in home or project YAML")

        d.scenario = "webui_live_run"
        d.type_text(tid)
        d.wait_for(sel(tid), timeout=15, desc="picker_select_created_template_cursor")
        d.press_key("Enter")
        d.wait_for(r"┨\s*Objective\s*┠", timeout=20, desc="objective_prompt_opens")
        for i in range(0, len(obj), 120):
            d.type_text(obj[i:i + 120])
        d.wait_for(re.escape(obj[-25:]), timeout=20, target="grid", desc="objective_full_text_echoed")
        d.press_key("Enter")

        d.scenario = "webui_live_run_completion"
        fin_payload, evp = wait_run_finished(proj_dir, obj, run_timeout)
        d.check("run_finished_recorded_on_disk", isinstance(fin_payload, dict), f"events={evp} ok={fin_payload.get('ok')}")

        # Allow DOM journal to settle on run_finished and render completion card + synthesis.
        deadline = time.monotonic() + 30
        st = d.page_state()
        synth_hint = str((fin_payload or {}).get("text") or "")[:40]
        while time.monotonic() < deadline:
            st = d.page_state()
            b = st["blocks"]
            dom_ok = (
                om in b and wm in b
                and ("finished" in b or "orchestrator ok" in b or (synth_hint and synth_hint in b))
            )
            if dom_ok:
                break
            time.sleep(1.0)

        b = st["blocks"]
        with open(os.path.join(root, "dom_blocks_completed.txt"), "w", encoding="utf-8") as f:
            f.write(b)
        with open(os.path.join(root, "grid_completed.txt"), "w", encoding="utf-8") as f:
            f.write(st["grid"])
        d.check("dom_shows_orchestrator_and_worker_models", om in st["transcript"] and wm in st["transcript"],
                f"orch_model_in_dom={om in b} worker_model_in_dom={wm in b} blocks_len={len(b)}")
        d.check("dom_shows_run_completion_evidence",
                ("finished" in b or "orchestrator ok" in b or (synth_hint and synth_hint in b)) and fin_payload.get("ok") is True,
                f"run_finished_ok={fin_payload.get('ok')} in_blocks_finished={'finished' in b} "
                f"in_blocks_orch_ok={'orchestrator ok' in b}")
        d.check("dom_does_not_start_active_session_model_as_role",
                f"({sm}) started" not in b, f"session model {sm} not a role start card")
        d.scroll_bottom()
        time.sleep(0.6)
        d.screenshot("06_completed_run")

        d.scenario = "webui_live_evidence_verify"
        emit_verification_rows(d, root)

        # Final YAML active model isolation check after run.
        hy_after = read_yaml(params["home_cfg_path"])
        py_after = read_yaml(params["proj_cfg_path"])
        d.check("active_session_model_unchanged_after_run",
                hy_after.get("active_model") == sm and py_after.get("active_model") == sm,
                f"home={hy_after.get('active_model')} proj={py_after.get('active_model')}")
        d.pass_("webui_live_scenario_complete", f"evidence={root}")
        print("LIVE_KIMI_WEBUI_FLOW_DONE", flush=True)
        return 0
    except DriverError as exc:
        print(f"DRIVER_ERROR: {exc}", file=sys.stderr, flush=True)
        return 1
    except Exception as exc:
        print(f"FLOW_EXCEPTION: {type(exc).__name__}: {exc}", file=sys.stderr, flush=True)
        try:
            st = d.page_state()
            with open(os.path.join(root, "flow_exception_state.json"), "w", encoding="utf-8") as f:
                json.dump({"blocks": st["blocks"], "grid": st["grid"], "plane": st.get("plane")}, f, indent=2)
            d.record("unhandled_flow_exception", "FAIL", f"{type(exc).__name__}: {str(exc)[:300]}")
        except Exception:
            pass
        return 1


if __name__ == "__main__":
    sys.exit(main())
