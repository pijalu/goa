#!/usr/bin/env python3
"""Verify orchestration run evidence for spec §12.2 and §13.3.

Checks an events.jsonl log against expected template, topology, role model /
provider / thinking bindings, exact artifact bytes, single completed delegation
to worker, successful worker completion, absence of crashes and active-session
model fallback, and resolved_config snapshot integrity.

Exit status 0 on PASS; 1 on any assertion failure (message on stderr).
"""

import argparse
import base64
import hashlib
import json
import os
import shutil
import sys


class VerifyError(Exception):
    pass


def load_events(path):
    events = []
    with open(path, "r", encoding="utf-8") as f:
        for lineno, line in enumerate(f, 1):
            line = line.strip()
            if not line:
                continue
            try:
                ev = json.loads(line)
            except json.JSONDecodeError as exc:
                raise VerifyError(f"{path}:{lineno} invalid JSON: {exc}") from exc
            if isinstance(ev, dict) and "type" in ev:
                events.append(ev)
    if not events:
        raise VerifyError(f"no events in {path}")
    return events


def find_events_for_objective(runs_dir, objective):
    matches = []
    if not os.path.isdir(runs_dir):
        raise VerifyError(f"runs dir does not exist: {runs_dir}")
    for entry in sorted(os.listdir(runs_dir)):
        cand = os.path.join(runs_dir, entry, "events.jsonl")
        if not os.path.isfile(cand):
            continue
        events = load_events(cand)
        for ev in events:
            if ev.get("type") == "run_started" and (ev.get("payload") or {}).get("objective") == objective:
                matches.append((cand, events))
                break
    if len(matches) != 1:
        raise VerifyError(
            f"expected exactly 1 run for objective {objective!r} in {runs_dir}, found {len(matches)}"
        )
    return matches[0]


def verify_role_bindings(ev, args):
    p = ev.get("payload") or {}
    if p.get("objective") != args.objective:
        raise VerifyError(f"objective mismatch: {p.get('objective')!r}")
    if p.get("config_source") != "template":
        raise VerifyError(f"config_source = {p.get('config_source')!r}, want 'template'")
    if p.get("template") != args.template:
        raise VerifyError(f"template = {p.get('template')!r}, want {args.template!r}")
    if p.get("snapshot_version") != 1:
        raise VerifyError(f"snapshot_version = {p.get('snapshot_version')!r}, want 1")
    if p.get("topology") != args.topology:
        raise VerifyError(f"topology = {p.get('topology')!r}, want {args.topology!r}")
    digest = p.get("config_digest") or ""
    if len(digest) != 64:
        raise VerifyError(f"config_digest invalid: {digest!r}")
    rc = p.get("resolved_config")
    if not isinstance(rc, dict):
        raise VerifyError("resolved_config missing")
    for forbidden_key in ("templates", "default_template"):
        if forbidden_key in rc:
            raise VerifyError(f"resolved_config must not embed {forbidden_key}")
    roles = rc.get("roles") or {}
    expected = {
        "orchestrator": (args.orch_model, args.orch_thinking),
        "worker": (args.worker_model, args.worker_thinking),
    }
    for role, (model, think) in expected.items():
        r = roles.get(role)
        if not isinstance(r, dict):
            raise VerifyError(f"resolved_config.roles.{role} missing")
        if r.get("model") != model or r.get("provider") != args.provider or r.get("thinking_level") != think:
            raise VerifyError(
                f"resolved role {role} = {r}, want model={model} provider={args.provider} thinking={think}"
            )
    for r in roles.values():
        if r.get("model") in args.forbid_model:
            raise VerifyError(f"role fell back to forbidden model: {r}")
    return rc, roles


def verify_agents(events, args):
    started = [e for e in events if e.get("type") == "agent_started"]
    if not started:
        raise VerifyError("no agent_started events")
    for e in started:
        m = e.get("model")
        if m in args.forbid_model:
            raise VerifyError(f"agent_started used forbidden model {m!r}")
        if e.get("role") not in ("orchestrator", "worker"):
            raise VerifyError(f"unexpected role started: {e.get('role')!r}")

    expected = {
        "orchestrator": (args.orch_model, args.orch_thinking),
        "worker": (args.worker_model, args.worker_thinking),
    }
    counts = {}
    for role, (model, think) in expected.items():
        rows = [e for e in started if e.get("role") == role]
        if not rows:
            raise VerifyError(f"no agent_started for {role}")
        for e in rows:
            p = e.get("payload") or {}
            if e.get("model") != model or p.get("provider") != args.provider or p.get("thinking") != think:
                raise VerifyError(
                    f"{role} agent_started binding mismatch: model={e.get('model')!r} "
                    f"provider={p.get('provider')!r} thinking={p.get('thinking')!r}"
                )
        counts[role] = len(rows)

    finished = [e for e in events if e.get("type") == "agent_finished"]
    outcomes = {}
    for e in finished:
        p = e.get("payload") or {}
        out = p.get("outcome")
        if out != "ok":
            raise VerifyError(f"agent_finished non-ok outcome for {e.get('role')}: {out!r} ({p.get('error') or p.get('reason') or ''})")
        outcomes.setdefault(e.get("role"), 0)
        outcomes[e.get("role")] += 1
    for role in ("orchestrator", "worker"):
        if outcomes.get(role, 0) < 1:
            raise VerifyError(f"no agent_finished ok for {role}")
    return counts, outcomes, finished


def verify_tools(events, args):
    calls = [
        e for e in events
        if e.get("type") == "agent_tool_call" and not (e.get("payload") or {}).get("is_delta", False)
    ]
    results = [e for e in events if e.get("type") == "agent_tool_result"]

    def results_for(call_id):
        return [r for r in results if (r.get("payload") or {}).get("call_id") == call_id]

    delegates = [
        e for e in calls
        if (e.get("payload") or {}).get("tool") == "delegate"
    ]
    if len(delegates) != 1:
        raise VerifyError(f"complete delegate tool calls = {len(delegates)}, want exactly 1")
    dcall = delegates[0]
    dp = dcall.get("payload") or {}
    if dcall.get("role") != "orchestrator":
        raise VerifyError(f"delegate called by role {dcall.get('role')!r}, want orchestrator")
    try:
        dargs = json.loads(dp.get("input") or "")
    except json.JSONDecodeError as exc:
        raise VerifyError(f"delegate input is not valid JSON: {dp.get('input')!r}") from exc
    if not isinstance(dargs, dict) or dargs.get("role") != "worker":
        raise VerifyError(f"delegate target role = {dargs.get('role') if isinstance(dargs, dict) else dargs!r}, want 'worker'")
    dcid = dp.get("call_id")
    if not dcid:
        raise VerifyError("delegate call_id empty")
    dres = results_for(dcid)
    if not dres:
        raise VerifyError(f"delegate call {dcid} has no agent_tool_result")
    for r in dres:
        if (r.get("payload") or {}).get("ok") is not True:
            raise VerifyError(f"delegate result not ok: {(r.get('payload') or {}).get('text')!r}")

    wcalls = [
        e for e in calls
        if e.get("role") == "worker" and (e.get("payload") or {}).get("tool") == "write"
    ]
    if not wcalls:
        raise VerifyError("worker issued no write tool call")
    any_write_ok = False
    for wc in wcalls:
        wres = results_for((wc.get("payload") or {}).get("call_id"))
        if any((r.get("payload") or {}).get("ok") is True for r in wres):
            any_write_ok = True
    if not any_write_ok:
        raise VerifyError("no successful worker write tool result")

    failed_results = [r for r in results if (r.get("payload") or {}).get("ok") is False]
    return len(calls), len(results), len(failed_results)


def verify_run(events, args, artifact_path):
    starts = [
        e for e in events
        if e.get("type") == "run_started" and (e.get("payload") or {}).get("objective") == args.objective
    ]
    if len(starts) != 1:
        raise VerifyError(f"run_started with exact objective = {len(starts)}, want 1")
    rc, roles = verify_role_bindings(starts[0], args)
    acounts, outcomes, finished = verify_agents(events, args)
    ncalls, nresults, nfailed = verify_tools(events, args)

    fins = [e for e in events if e.get("type") == "run_finished"]
    if len(fins) != 1 or (fins[0].get("payload") or {}).get("ok") is not True:
        raise VerifyError(f"run_finished count/ok invalid: {[e.get('payload') for e in fins]}")

    with open(artifact_path, "rb") as f:
        raw = f.read()
    if raw != args.expect_bytes:
        raise VerifyError(
            f"artifact bytes mismatch: got {len(raw)} bytes {raw[:80]!r}, want {len(args.expect_bytes)} bytes {args.expect_bytes[:80]!r}"
        )

    messages = [
        (e.get("role"), (e.get("payload") or {}).get("text", ""))
        for e in events if e.get("type") == "agent_message"
    ]
    return {
        "run_id": starts[0].get("run_id"),
        "run_finished_ok": True,
        "roles": roles,
        "agent_started_count": acounts,
        "agent_finished_outcomes": outcomes,
        "complete_tool_calls": ncalls,
        "tool_results": nresults,
        "failed_tool_results": nfailed,
        "delegate_call_id": next(
            (e.get("payload") or {}).get("call_id")
            for e in events if e.get("type") == "agent_tool_call"
            and (e.get("payload") or {}).get("tool") == "delegate"
        ),
        "agent_messages": len(messages),
        "artifact_path": os.path.abspath(artifact_path),
        "artifact_bytes": len(raw),
        "artifact_sha256": hashlib.sha256(raw).hexdigest(),
        "run_finished_text": next(
            ((e.get("payload") or {}).get("text") for e in finished if e.get("role") == "orchestrator"),
            "",
        ),
    }


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--events")
    ap.add_argument("--runs-dir")
    ap.add_argument("--objective", required=True)
    ap.add_argument("--template", required=True)
    ap.add_argument("--topology", default="hub")
    ap.add_argument("--provider", required=True)
    ap.add_argument("--orch-model", required=True)
    ap.add_argument("--orch-thinking", required=True)
    ap.add_argument("--worker-model", required=True)
    ap.add_argument("--worker-thinking", required=True)
    ap.add_argument("--forbid-model", action="append", default=[])
    ap.add_argument("--artifact")
    ap.add_argument("--expect-b64")
    ap.add_argument("--expect-hex")
    ap.add_argument("--copy-events-to")
    ap.add_argument("--report-json")
    args = ap.parse_args()

    if bool(args.expect_b64) == bool(args.expect_hex):
        ap.error("provide exactly one of --expect-b64 or --expect-hex")
    args.expect_bytes = (
        base64.b64decode(args.expect_b64) if args.expect_b64 else bytes.fromhex(args.expect_hex)
    )

    try:
        if args.events:
            events = load_events(args.events)
            ev_path = args.events
        elif args.runs_dir:
            ev_path, events = find_events_for_objective(args.runs_dir, args.objective)
        else:
            raise VerifyError("one of --events or --runs-dir is required")
        artifact = args.artifact
        if not artifact and args.runs_dir:
            # Default: artifact in project root (parent of .goa/orchestrator).
            proj = os.path.dirname(os.path.dirname(os.path.abspath(args.runs_dir)))
            candidates = [f for f in os.listdir(proj) if f.endswith(".txt")]
            if len(candidates) == 1:
                artifact = os.path.join(proj, candidates[0])
        if not artifact:
            raise VerifyError("--artifact required")
        report = verify_run(events, args, artifact)
        report["events_path"] = os.path.abspath(ev_path)
        if args.copy_events_to:
            os.makedirs(os.path.dirname(os.path.abspath(args.copy_events_to)), exist_ok=True)
            shutil.copyfile(ev_path, args.copy_events_to)
        if args.report_json:
            os.makedirs(os.path.dirname(os.path.abspath(args.report_json)), exist_ok=True)
            with open(args.report_json, "w", encoding="utf-8") as f:
                json.dump(report, f, indent=2, sort_keys=True)
        print("PASS " + json.dumps(report, sort_keys=True))
        return 0
    except (VerifyError, OSError) as exc:
        print(f"FAIL {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
